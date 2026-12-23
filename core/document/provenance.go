package document

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json/jsontext"
	"errors"
	"fmt"
	"slices"
	"unicode/utf8"

	"github.com/Tangerg/scope/jsonschema/jsoncodec"
)

// ErrUnversionedSource reports a document that does not name a source and its
// revision.
var ErrUnversionedSource = errors.New("document: source revision is unknown")

// Provenance states where a document came from. Source and Revision identify
// the original and are either both set or both empty. Chunks, Bytes, and Page
// locate the document within it.
type Provenance struct {
	Source   string     `json:"source,omitempty"`
	Revision string     `json:"revision,omitempty"`
	Chunks   []Chunk    `json:"chunks,omitempty"`
	Bytes    *ByteRange `json:"bytes,omitzero"`
	Page     int        `json:"page,omitzero"` // one-based; zero means unknown
}

// Chunk locates a part within its parent, counting only the parts that were
// kept. Splitting a part again appends another Chunk.
type Chunk struct {
	Parent string `json:"parent,omitempty"`
	Index  int    `json:"index"`
	Total  int    `json:"total"`
}

func (c Chunk) Validate() error {
	if !utf8.ValidString(c.Parent) || c.Index < 0 || c.Index >= c.Total {
		return fmt.Errorf("%w: invalid chunk position", ErrInvalidDocument)
	}
	return nil
}

func (c *Chunk) MarshalJSONTo(encoder *jsontext.Encoder) error {
	if err := c.Validate(); err != nil {
		return err
	}
	return jsoncodec.Encode(encoder, (*wireChunk)(c))
}

func (c *Chunk) UnmarshalJSONFrom(decoder *jsontext.Decoder) error {
	type wire struct {
		Parent string `json:"parent,omitempty"`
		Index  *int   `json:"index"`
		Total  *int   `json:"total"`
	}
	decoded, err := jsoncodec.Decode[wire](decoder)
	if err != nil {
		return fmt.Errorf("%w: chunk: %w", ErrInvalidDocument, err)
	}
	if decoded.Index == nil || decoded.Total == nil {
		return fmt.Errorf("%w: chunk requires index and total", ErrInvalidDocument)
	}
	candidate := Chunk{Parent: decoded.Parent, Index: *decoded.Index, Total: *decoded.Total}
	if err := candidate.Validate(); err != nil {
		return err
	}
	*c = candidate
	return nil
}

type wireChunk Chunk

func (Chunk) JSONSchemaModel() any { return wireChunk{} }

// ByteRange is a half-open interval of the original bytes. A nil range is
// unknown.
type ByteRange struct {
	Start int64 `json:"start"`
	End   int64 `json:"end"`
}

func (b ByteRange) Validate() error {
	if b.Start < 0 || b.End < b.Start {
		return fmt.Errorf("%w: invalid original byte range", ErrInvalidDocument)
	}
	return nil
}

func (b *ByteRange) MarshalJSONTo(encoder *jsontext.Encoder) error {
	if err := b.Validate(); err != nil {
		return err
	}
	return jsoncodec.Encode(encoder, (*wireByteRange)(b))
}

func (b *ByteRange) UnmarshalJSONFrom(decoder *jsontext.Decoder) error {
	type wire struct {
		Start *int64 `json:"start"`
		End   *int64 `json:"end"`
	}
	decoded, err := jsoncodec.Decode[wire](decoder)
	if err != nil {
		return fmt.Errorf("%w: byte range: %w", ErrInvalidDocument, err)
	}
	if decoded.Start == nil || decoded.End == nil {
		return fmt.Errorf("%w: byte range requires start and end", ErrInvalidDocument)
	}
	candidate := ByteRange{Start: *decoded.Start, End: *decoded.End}
	if err := candidate.Validate(); err != nil {
		return err
	}
	*b = candidate
	return nil
}

type wireByteRange ByteRange

func (ByteRange) JSONSchemaModel() any { return wireByteRange{} }

// NewProvenance uses the digest of data as the revision. An empty source has no
// provenance.
func NewProvenance(source string, data []byte) *Provenance {
	if source == "" {
		return nil
	}
	sum := sha256.Sum256(data)
	return &Provenance{Source: source, Revision: "sha256:" + hex.EncodeToString(sum[:])}
}

func (p *Provenance) Clone() *Provenance {
	if p == nil {
		return nil
	}
	clone := *p
	clone.Chunks = slices.Clone(p.Chunks)
	if p.Bytes != nil {
		b := *p.Bytes
		clone.Bytes = &b
	}
	return &clone
}

// Excerpt returns the provenance of a part of the document whose byte range in
// the original is unknown.
func (p *Provenance) Excerpt() *Provenance {
	if p == nil || (p.Source == "" && len(p.Chunks) == 0 && p.Page == 0) {
		return nil
	}
	clone := *p
	clone.Bytes = nil
	clone.Chunks = slices.Clone(p.Chunks)
	return &clone
}

// Split returns the provenance of part index out of total, whose byte range in
// the original is unknown.
func (p *Provenance) Split(parent string, index, total int) *Provenance {
	chunk := p.Excerpt()
	if chunk == nil {
		chunk = &Provenance{}
	}
	chunk.Chunks = append(chunk.Chunks, Chunk{Parent: parent, Index: index, Total: total})
	return chunk
}

func (p *Provenance) Validate() error {
	if p == nil {
		return nil
	}
	if err := SourceName(p.Source).Validate(); err != nil {
		return err
	}
	if (p.Source == "") != (p.Revision == "") || !validProvenanceText(p.Revision) {
		return fmt.Errorf("%w: provenance requires a source and its revision together", ErrInvalidDocument)
	}
	if p.Source == "" && len(p.Chunks) == 0 && p.Page == 0 && p.Bytes == nil {
		return fmt.Errorf("%w: provenance contains no source or location", ErrInvalidDocument)
	}
	if p.Page < 0 {
		return fmt.Errorf("%w: invalid original page", ErrInvalidDocument)
	}
	if p.Bytes != nil {
		if err := p.Bytes.Validate(); err != nil {
			return err
		}
	}
	for _, c := range p.Chunks {
		if err := c.Validate(); err != nil {
			return err
		}
	}
	return nil
}

// RequireRevision returns [ErrUnversionedSource] unless p names a source and
// its revision.
func (p *Provenance) RequireRevision() error {
	if err := p.Validate(); err != nil {
		return err
	}
	if p == nil || p.Source == "" {
		return ErrUnversionedSource
	}
	return nil
}
