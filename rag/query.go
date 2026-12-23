package rag

import (
	"errors"
	"fmt"
	"strings"
	"unicode/utf8"
)

var (
	ErrInvalidQuery = errors.New("rag: invalid query")
	ErrNilRetriever = errors.New("rag: retriever must not be nil")
)

// Query is the text to retrieve documents for. The zero value is invalid.
type Query struct {
	text string
}

// NewQuery returns the query for text without its surrounding white space. The
// rest must be valid UTF-8 and not empty.
func NewQuery(text string) (Query, error) {
	trimmed := strings.TrimSpace(text)
	if !utf8.ValidString(trimmed) {
		return Query{}, fmt.Errorf("%w: text must be valid UTF-8", ErrInvalidQuery)
	}
	if trimmed == "" {
		return Query{}, fmt.Errorf("%w: text must not be blank", ErrInvalidQuery)
	}
	return Query{text: trimmed}, nil
}

// Validate returns an error only for the zero value.
func (q Query) Validate() error {
	if q.text == "" {
		return fmt.Errorf("%w: zero query", ErrInvalidQuery)
	}
	return nil
}

func (q Query) Text() string { return q.text }
