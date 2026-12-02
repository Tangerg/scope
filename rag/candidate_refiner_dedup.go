package rag

import (
	"context"
)

var _ Refiner = Deduplicator{}

// Deduplicator is the [Refiner] that keeps the highest-scoring candidate for
// each nonempty document ID within the same source revision and location. Its
// zero value is ready to use. For unversioned local data, the caller owns the
// ID namespace. Identities retain first-seen order, and equal scores retain
// the first candidate. Documents without an ID remain distinct because the
// framework cannot prove they are duplicates.
type Deduplicator struct{}

func (d Deduplicator) Refine(ctx context.Context, query Query, candidates Candidates) (Candidates, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if err := query.Validate(); err != nil {
		return nil, err
	}
	if err := candidates.Validate(); err != nil {
		return nil, err
	}
	positions := make(map[documentKey]int, len(candidates))
	selected := make(Candidates, 0, len(candidates))
	for _, candidate := range candidates {
		key, err := candidate.documentKey()
		if err != nil {
			return nil, err
		}
		if key.id != "" {
			if position, exists := positions[key]; exists {
				if candidate.Score > selected[position].Score {
					selected[position] = candidate
				}
				continue
			}
			positions[key] = len(selected)
		}
		selected = append(selected, candidate)
	}
	return selected.Clone(), nil
}
