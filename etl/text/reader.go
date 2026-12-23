// Package text reads plain text into documents and writes documents to text files.
package text

import (
	"context"
	"fmt"
	"io"
	"strings"

	"github.com/Tangerg/scope/core/document"
	"github.com/Tangerg/scope/etl"
	"github.com/Tangerg/scope/etl/internal/origin"
)

// Reader makes one document of its source, or none if the source is blank.
type Reader struct {
	source *origin.Stream
}

type ReaderConfig struct {
	SourceName   string
	SourceBudget etl.SourceBudget
}

func NewReader(source io.Reader, config ReaderConfig) (*Reader, error) {
	stream, err := origin.NewStream(source, config.SourceName, config.SourceBudget)
	if err != nil {
		return nil, fmt.Errorf("text reader: %w", err)
	}
	return &Reader{source: stream}, nil
}

func (r *Reader) Read(ctx context.Context) ([]*document.Document, error) {
	data, p, err := r.source.Read(ctx)
	if err != nil {
		return nil, fmt.Errorf("text reader: read source: %w", err)
	}
	text := string(data)
	if strings.TrimSpace(text) == "" {
		return nil, nil
	}

	doc, err := document.NewDocument(text, nil)
	if err != nil {
		return nil, fmt.Errorf("text reader: build document: %w", err)
	}
	doc.Provenance = origin.Span(p, 0, int64(len(data)))
	return []*document.Document{doc}, nil
}
