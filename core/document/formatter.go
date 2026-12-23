package document

import (
	"errors"
	"fmt"
)

// ErrUnsupportedMedia reports media that a [Formatter] cannot render as text.
var ErrUnsupportedMedia = errors.New("document: formatter does not support media")

// Formatter renders documents as text under one fixed policy.
type Formatter interface {
	// Format neither changes nor keeps doc. It is deterministic, because chunk
	// identities and embeddings derive from its text, and it fails for media it
	// cannot render.
	Format(doc *Document) (string, error)
}

type FormatterFunc func(*Document) (string, error)

func (f FormatterFunc) Format(doc *Document) (string, error) { return f(doc) }

// TextFormatter renders the text alone and rejects media with
// ErrUnsupportedMedia.
type TextFormatter struct{}

var _ Formatter = TextFormatter{}

func (TextFormatter) Format(doc *Document) (string, error) {
	if err := doc.Validate(); err != nil {
		return "", fmt.Errorf("document: format: %w", err)
	}
	if doc.Media != nil {
		return "", ErrUnsupportedMedia
	}
	return doc.Text, nil
}
