package rag

import (
	"context"
	"encoding/json/jsontext"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/Tangerg/scope/core/document"
	"github.com/Tangerg/scope/jsonschema/jsoncodec"
)

var (
	// ErrInvalidAugmentation reports a text or evidence that cannot go into a
	// prompt.
	ErrInvalidAugmentation = errors.New("rag: invalid augmentation")
	ErrNilAugmenter        = errors.New("rag: augmenter must not be nil")
)

// Augmentation is the text that replaces the user's text in a prompt, with its
// citations. The zero value keeps the original input, including parts that are
// not text. An Augmentation is immutable.
type Augmentation struct {
	replacementText *string
	citations       Citations
}

// Citations holds the candidates that a prompt cites. Their position determines
// their marker, which [CitationMarker] returns. Citations is immutable, and its
// zero value is empty.
type Citations struct{ selected Candidates }

func (c Citations) Len() int { return len(c.selected) }

// Candidates returns a copy of the cited candidates in the order of their
// markers.
func (c Citations) Candidates() Candidates { return c.selected.Clone() }

// ErrUnknownCitation reports a marker that is malformed or has no citation.
var ErrUnknownCitation = errors.New("rag: unknown citation marker")

// ErrUnidentifiedCitation reports a cited document without an ID.
var ErrUnidentifiedCitation = errors.New("rag: citation requires a document ID")

// Resolve returns a copy of the document that marker cites. The marker must be
// exactly what [CitationMarker] returns. A document without a source revision
// returns [document.ErrUnversionedSource], and one without an ID returns
// [ErrUnidentifiedCitation].
//
// Resolve does not check that the document supports what the model wrote.
func (c Citations) Resolve(marker string) (*document.Document, error) {
	if len(marker) < 3 || marker[0] != '[' || marker[len(marker)-1] != ']' {
		return nil, ErrUnknownCitation
	}
	n, err := strconv.Atoi(marker[1 : len(marker)-1])
	if err != nil || n < 1 || n > len(c.selected) || CitationMarker(n-1) != marker {
		return nil, ErrUnknownCitation
	}
	doc := c.selected[n-1].Document
	if err := doc.Provenance.RequireRevision(); err != nil {
		return nil, fmt.Errorf("rag: citation %s: %w", marker, err)
	}
	if strings.TrimSpace(doc.ID) == "" {
		return nil, fmt.Errorf("%w: %s", ErrUnidentifiedCitation, marker)
	}
	return doc.Clone(), nil
}

// MarshalJSONTo encodes the cited candidates as an array in the order of their
// markers.
func (c *Citations) MarshalJSONTo(encoder *jsontext.Encoder) error {
	return jsoncodec.Encode(encoder, &c.selected)
}

// CitationMarker returns the marker of the citation at a zero-based index. The
// first marker is "[1]".
func CitationMarker(index int) string { return fmt.Sprintf("[%d]", index+1) }

// NewAugmentation returns an Augmentation that replaces the user's text with
// text, even if both are equal. The text must be valid UTF-8 and not blank.
func NewAugmentation(text string) (Augmentation, error) {
	if !utf8.ValidString(text) {
		return Augmentation{}, fmt.Errorf("%w: text must be valid UTF-8", ErrInvalidAugmentation)
	}
	if strings.TrimSpace(text) == "" {
		return Augmentation{}, fmt.Errorf("%w: text must not be blank", ErrInvalidAugmentation)
	}
	return Augmentation{replacementText: new(text)}, nil
}

// ReplacementText returns the new text, or false if the original input stays.
func (a Augmentation) ReplacementText() (string, bool) {
	if a.replacementText == nil {
		return "", false
	}
	return *a.replacementText, true
}

func (a Augmentation) Citations() Citations { return a.citations }

type Augmenter interface {
	// Augment returns the text that replaces the user's, with a citation for
	// each marker in it. candidates are in order of relevance.
	Augment(ctx context.Context, query Query, candidates Candidates) (Augmentation, error)
}

type AugmenterFunc func(context.Context, Query, Candidates) (Augmentation, error)

func (a AugmenterFunc) Augment(ctx context.Context, query Query, candidates Candidates) (Augmentation, error) {
	return a(ctx, query, candidates)
}
