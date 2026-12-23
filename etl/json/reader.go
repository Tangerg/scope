// Package json reads JSON into documents.
package json

import (
	"bytes"
	"context"
	"encoding/json/jsontext"
	"errors"
	"fmt"
	"io"

	"github.com/Tangerg/scope/core/document"
	"github.com/Tangerg/scope/etl"
	"github.com/Tangerg/scope/etl/internal/origin"
)

// Reader makes one document of each element of a top-level array, or a single
// document of any other value. The text is the JSON as written in the source.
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
		return nil, fmt.Errorf("json reader: %w", err)
	}
	return &Reader{source: stream}, nil
}

func (r *Reader) Read(ctx context.Context) ([]*document.Document, error) {
	data, provenance, err := r.source.Read(ctx)
	if err != nil {
		return nil, fmt.Errorf("json reader: read source: %w", err)
	}
	dec := jsontext.NewDecoder(bytes.NewReader(data))
	var docs []*document.Document
	if dec.PeekKind() == jsontext.KindBeginArray {
		docs, err = readElements(ctx, dec, provenance)
	} else {
		var doc *document.Document
		doc, err = readValue(dec, provenance)
		docs = []*document.Document{doc}
	}
	if err != nil {
		return nil, err
	}
	if _, err = dec.ReadToken(); !errors.Is(err, io.EOF) {
		return nil, errors.New("json reader: invalid trailing input")
	}
	if err = ctx.Err(); err != nil {
		return nil, err
	}
	return docs, nil
}

func readElements(ctx context.Context, dec *jsontext.Decoder, provenance *document.Provenance) ([]*document.Document, error) {
	if _, err := dec.ReadToken(); err != nil {
		return nil, err
	}
	var docs []*document.Document
	for dec.PeekKind() != jsontext.KindEndArray {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		doc, err := readValue(dec, provenance)
		if err != nil {
			return nil, err
		}
		docs = append(docs, doc)
	}
	if _, err := dec.ReadToken(); err != nil {
		return nil, err
	}
	for index, doc := range docs {
		span := doc.Provenance
		doc.Provenance = provenance.Split("", index, len(docs))
		if span != nil {
			doc.Provenance.Bytes = span.Bytes
		}
	}
	return docs, nil
}

func readValue(dec *jsontext.Decoder, provenance *document.Provenance) (*document.Document, error) {
	raw, err := dec.ReadValue()
	if err != nil {
		return nil, fmt.Errorf("json reader: decode value: %w", err)
	}
	doc, err := document.NewDocument(string(raw), nil)
	if err != nil {
		return nil, err
	}
	end := dec.InputOffset()
	doc.Provenance = origin.Span(provenance, end-int64(len(raw)), end)
	return doc, nil
}
