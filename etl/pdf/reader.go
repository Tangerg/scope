package pdf

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"strings"

	"github.com/samber/lo"

	"github.com/Tangerg/scope/core/document"
	coremetadata "github.com/Tangerg/scope/core/metadata"
	"github.com/Tangerg/scope/etl"
	"github.com/Tangerg/scope/etl/internal/origin"
	"github.com/Tangerg/scope/etl/pdf/internal/parser"
)

const (
	MetadataPagesTotal = "pdf.pages.total"

	DefaultMaxPages = 10_000
)

// ErrPartialRead accompanies usable output when one or more pages could not be read.
var ErrPartialRead = errors.New("pdf reader: one or more pages could not be read")

// ErrPageLimit prevents an untrusted page count from driving allocation or work.
var ErrPageLimit = errors.New("pdf reader: page limit exceeded")

var ErrInvalidPassword = parser.ErrInvalidPassword

var ErrUnsupportedFontEncoding = parser.ErrUnsupportedFontEncoding

// ReaderConfig controls PDF extraction. PerPage emits one document per readable
// page. Metadata is cloned by NewReader,
// and cannot contain the reader's page total key. A zero
// SourceBudget uses [etl.DefaultMaxSourceBytes]. A zero MaxPages uses
// [DefaultMaxPages], independently of the encoded source's byte size.
type ReaderConfig struct {
	PerPage    bool
	SourceName string
	// Revisions 2–4 derive keys from bytes. Accepting encoded bytes avoids
	// guessing the text encoding used by the document's producer.
	UserPassword []byte
	Metadata     coremetadata.Map
	SourceBudget etl.SourceBudget
	MaxPages     int
	ParseBudget  ParseBudget
}

type Reader struct {
	source        io.ReaderAt
	size          int64
	perPage       bool
	sourceName    string
	sourceBudget  etl.SourceBudget
	userPassword  []byte
	extraMetadata coremetadata.Map
	maxPages      int
	parseLimits   parser.Limits
}

// NewReader rejects an oversized source here instead of while extracting,
// because the size is known up front and a budget enforced mid-parse would have
// already allocated the pages it was meant to prevent. The [io.ReaderAt] and
// explicit size are required by the PDF format itself, which is read by random
// access from a trailer rather than streamed.
func NewReader(source io.ReaderAt, size int64, config ReaderConfig) (*Reader, error) {
	if lo.IsNil(source) {
		return nil, errors.New("pdf reader: source must not be nil")
	}
	if err := document.SourceName(config.SourceName).Validate(); err != nil {
		return nil, fmt.Errorf("pdf reader: %w", err)
	}
	if size <= 0 {
		return nil, errors.New("pdf reader: size must be positive")
	}
	if size > config.SourceBudget.MaxBytes() {
		return nil, fmt.Errorf(
			"pdf reader: %w: source is %d bytes; maximum is %d bytes",
			etl.ErrSourceTooLarge,
			size,
			config.SourceBudget.MaxBytes(),
		)
	}
	if config.MaxPages < 0 {
		return nil, errors.New("pdf reader: maximum pages must not be negative")
	}
	maxPages := config.MaxPages
	if maxPages == 0 {
		maxPages = DefaultMaxPages
	}
	limits, err := config.ParseBudget.limits()
	if err != nil {
		return nil, err
	}
	r := &Reader{
		source:     source,
		size:       size,
		perPage:    config.PerPage,
		sourceName: config.SourceName, sourceBudget: config.SourceBudget,
		userPassword:  bytes.Clone(config.UserPassword),
		extraMetadata: config.Metadata.Clone(),
		maxPages:      maxPages,
		parseLimits:   limits,
	}
	if err := r.extraMetadata.Validate(); err != nil {
		return nil, fmt.Errorf("pdf reader: invalid metadata: %w", err)
	}
	for _, key := range [...]string{MetadataPagesTotal} {
		if _, exists := r.extraMetadata[key]; exists {
			return nil, fmt.Errorf("pdf reader: metadata key %q is owned by the reader", key)
		}
	}
	return r, nil
}

// Read skips pages that fail to parse and reports them through
// [ErrPartialRead] alongside the documents that were decoded. A document-level
// parse failure, cancellation or exhausted ParseBudget returns no documents.
func (r *Reader) Read(ctx context.Context) ([]*document.Document, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	var p *document.Provenance
	source := r.source
	if r.sourceName != "" {
		// Parse the same bounded snapshot that was hashed. A second pass over a
		// mutable ReaderAt cannot attest that the pages came from those bytes.
		raw, originInfo, readErr := origin.Read(ctx, io.NewSectionReader(source, 0, r.size), r.sourceBudget, r.sourceName)
		if readErr != nil {
			return nil, readErr
		}
		if int64(len(raw)) != r.size {
			return nil, io.ErrUnexpectedEOF
		}
		source = bytes.NewReader(raw)
		p = originInfo
	}
	pdfReader, err := r.openReader(ctx, source)
	if err != nil {
		return nil, err
	}

	total, err := pdfReader.NumPage()
	if err != nil {
		return nil, fmt.Errorf("pdf: parse: %w", err)
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if total < 0 {
		return nil, errors.New("pdf: malformed document: negative page count")
	}
	if total > r.maxPages {
		return nil, fmt.Errorf("%w: declared %d pages; maximum is %d", ErrPageLimit, total, r.maxPages)
	}
	if r.perPage {
		return r.readPages(ctx, pdfReader, total, p)
	}
	return r.readWhole(ctx, pdfReader, total, p)
}

func (r *Reader) openReader(ctx context.Context, source io.ReaderAt) (*parser.Reader, error) {
	pdfReader, err := parser.NewReader(ctx, source, r.size, r.parseLimits, r.userPassword)
	if err != nil {
		return nil, fmt.Errorf("pdf: open: %w", err)
	}
	return pdfReader, nil
}

func (r *Reader) readWhole(ctx context.Context, pdfReader *parser.Reader, total int, p *document.Provenance) ([]*document.Document, error) {
	var body strings.Builder
	failures, err := r.pageTexts(ctx, pdfReader, total, func(_ int, text string) error {
		if body.Len() > 0 {
			body.WriteString("\n\n")
		}
		body.WriteString(text)
		return nil
	})
	if err != nil {
		return nil, err
	}
	if body.Len() == 0 {
		return nil, failures.err()
	}
	doc, err := document.NewDocument(body.String(), nil)
	if err != nil {
		return nil, fmt.Errorf("pdf: build document: %w", err)
	}
	doc.Metadata, err = r.baseMetadata(total)
	if err != nil {
		return nil, fmt.Errorf("pdf: encode metadata: %w", err)
	}
	doc.Provenance = p
	return []*document.Document{doc}, failures.err()
}

func (r *Reader) readPages(ctx context.Context, pdfReader *parser.Reader, total int, p *document.Provenance) ([]*document.Document, error) {
	docs := make([]*document.Document, 0, total)
	failures, err := r.pageTexts(ctx, pdfReader, total, func(page int, text string) error {
		doc, err := document.NewDocument(text, nil)
		if err != nil {
			return fmt.Errorf("pdf: page %d build: %w", page, err)
		}
		md, err := r.baseMetadata(total)
		if err != nil {
			return fmt.Errorf("pdf: page %d metadata: %w", page, err)
		}
		doc.Provenance = p.Clone()
		if doc.Provenance == nil {
			doc.Provenance = &document.Provenance{}
		}
		doc.Provenance.Page = page
		doc.Metadata = md
		docs = append(docs, doc)
		return nil
	})
	if err != nil {
		return nil, err
	}
	return docs, failures.err()
}

// pageTexts visits the trimmed text of every readable, nonblank page in order.
// Pages are read one at a time so a malformed page is skipped and reported in
// failures instead of aborting the document. Cancellation, an exhausted parse
// budget and visit errors end the read; the caller then discards its output.
func (r *Reader) pageTexts(ctx context.Context, pdfReader *parser.Reader, total int, visit func(page int, text string) error) (failures pageErrors, err error) {
	for index := range total {
		page := index + 1
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		text, err := r.pageText(pdfReader, page)
		if ctxErr := ctx.Err(); ctxErr != nil {
			return nil, ctxErr
		}
		if err != nil {
			if errors.Is(err, ErrParseBudget) {
				return nil, err
			}
			failures = append(failures, err)
			continue
		}
		text = strings.TrimSpace(text)
		if text == "" {
			continue
		}
		if err := visit(page, text); err != nil {
			return nil, err
		}
	}
	return failures, nil
}

func (r *Reader) baseMetadata(total int) (coremetadata.Map, error) {
	md := r.extraMetadata.Clone()
	if err := md.Set(MetadataPagesTotal, total); err != nil {
		return nil, err
	}
	return md, nil
}

type pageErrors []error

func (p pageErrors) err() error {
	if len(p) == 0 {
		return nil
	}
	return fmt.Errorf("%w: %w", ErrPartialRead, errors.Join(p...))
}

// pageText reads one page; a malformed page becomes a skippable error.
func (*Reader) pageText(pdfReader *parser.Reader, pageIndex int) (string, error) {
	page, err := pdfReader.Page(pageIndex)
	if err != nil {
		return "", fmt.Errorf("page %d: %w", pageIndex, err)
	}
	if page.V.IsNull() {
		return "", fmt.Errorf("page %d: declared page is missing", pageIndex)
	}
	text, err := page.PlainText()
	if err != nil {
		return "", fmt.Errorf("page %d: %w", pageIndex, err)
	}
	return text, nil
}
