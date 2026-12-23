package rag

import (
	jsonv2 "encoding/json/v2"
	"fmt"
	"strings"
)

// Excerpt is the text of a candidate that goes into a prompt. Content need not
// occur in the document.
type Excerpt struct {
	Candidate Candidate
	Content   string
}

// Evidence holds the excerpts for a prompt. Their position determines their
// marker, which [CitationMarker] returns.
type Evidence []Excerpt

// Render returns the JSON array that [Evidence.Augment] puts into the prompt,
// for example to count its tokens.
func (e Evidence) Render() (string, error) {
	type item struct {
		Citation string `json:"citation"`
		ID       string `json:"id,omitempty"`
		Content  string `json:"content"`
	}
	rows := make([]item, len(e))
	for i, excerpt := range e {
		if err := excerpt.Candidate.Validate(); err != nil {
			return "", fmt.Errorf("%w: excerpt %d: %w", ErrInvalidAugmentation, i, err)
		}
		if strings.TrimSpace(excerpt.Content) == "" {
			return "", fmt.Errorf("%w: excerpt %d is blank", ErrInvalidAugmentation, i)
		}
		rows[i] = item{Citation: CitationMarker(i), ID: excerpt.Candidate.Document.ID, Content: excerpt.Content}
	}
	data, err := jsonv2.Marshal(rows)
	if err != nil {
		return "", fmt.Errorf("%w: render evidence: %w", ErrInvalidAugmentation, err)
	}
	return string(data), nil
}

// Augment returns an [Augmentation] whose text is prefix, the rendered
// evidence, and suffix, and which cites every excerpt.
func (e Evidence) Augment(prefix, suffix string) (Augmentation, error) {
	block, err := e.Render()
	if err != nil {
		return Augmentation{}, err
	}
	a, err := NewAugmentation(prefix + block + suffix)
	if err != nil {
		return Augmentation{}, err
	}
	rows := make(Candidates, len(e))
	for i, x := range e {
		rows[i] = x.Candidate.Clone()
	}
	a.citations = Citations{selected: rows}
	return a, nil
}
