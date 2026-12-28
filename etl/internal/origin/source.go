// Package origin reads a source once, within its budget, and records in the
// provenance of each document which bytes of the source it came from.
package origin

import (
	"context"
	"io"

	"github.com/Tangerg/scope/core/document"
	"github.com/Tangerg/scope/etl"
)

func Read(ctx context.Context, r io.Reader, budget etl.SourceBudget, name string) ([]byte, *document.Provenance, error) {
	raw, err := budget.ReadAll(ctx, r)
	if err != nil {
		return nil, nil, err
	}
	p := document.NewProvenance(name, raw)
	if err := ctx.Err(); err != nil {
		return nil, nil, err
	}
	return raw, p, nil
}

func Span(p *document.Provenance, start, end int64) *document.Provenance {
	if p == nil {
		return nil
	}
	result := p.Clone()
	result.Bytes = &document.ByteRange{Start: start, End: end}
	return result
}

func Parts(ctx context.Context, p *document.Provenance, docs []*document.Document) ([]*document.Document, error) {
	for i, d := range docs {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		d.Provenance = p.Split("", i, len(docs))
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	return docs, nil
}
