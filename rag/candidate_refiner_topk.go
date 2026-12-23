package rag

import (
	"context"
	"errors"
	"slices"
)

var _ Refiner = (*TopKRefiner)(nil)

// TopKRefiner is the [Refiner] that [TopK] returns. The zero value is invalid.
type TopKRefiner struct {
	topK int
}

// TopK returns a [Refiner] that sorts candidates by descending score and keeps
// the first topK, which must be positive. Candidates with equal scores keep
// their order.
func TopK(topK int) (*TopKRefiner, error) {
	if topK < 1 {
		return nil, errors.New("rag: top K must be positive")
	}
	return &TopKRefiner{topK: topK}, nil
}

func (t *TopKRefiner) Refine(ctx context.Context, query Query, candidates Candidates) (Candidates, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if t == nil || t.topK < 1 {
		return nil, errors.New("rag: top K must be positive")
	}
	if err := query.Validate(); err != nil {
		return nil, err
	}
	if err := candidates.Validate(); err != nil {
		return nil, err
	}

	sorted := slices.Clone(candidates)
	sorted.sortByScore()
	return sorted[:min(t.topK, len(sorted))].Clone(), nil
}
