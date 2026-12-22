package origin

import (
	"context"
	"io"
	"sync/atomic"

	"github.com/samber/lo"

	"github.com/Tangerg/scope/core/document"
	"github.com/Tangerg/scope/etl"
)

// Stream admits one read of a sequential source, including a read that fails
// after advancing its offset. A caller cannot attest its suffix as a revision.
type Stream struct {
	source   io.Reader
	name     string
	budget   etl.SourceBudget
	admitted atomic.Bool
}

func NewStream(source io.Reader, name string, budget etl.SourceBudget) (*Stream, error) {
	if lo.IsNil(source) {
		return nil, etl.ErrNilSource
	}
	if err := document.SourceName(name).Validate(); err != nil {
		return nil, err
	}
	return &Stream{source: source, name: name, budget: budget}, nil
}

// Read leaves the source intact when ctx is already canceled.
func (s *Stream) Read(ctx context.Context) ([]byte, *document.Provenance, error) {
	if err := ctx.Err(); err != nil {
		return nil, nil, err
	}
	if !s.admitted.CompareAndSwap(false, true) {
		return nil, nil, etl.ErrSourceConsumed
	}
	return Read(ctx, s.source, s.budget, s.name)
}
