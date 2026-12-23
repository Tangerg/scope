package rag

import (
	"context"
)

var _ Refiner = Deduplicator{}

// Deduplicator is a [Refiner] that keeps one candidate for each document: the
// one with the highest score, or the first of them. Two candidates have the
// same document if its ID and provenance are equal, and a document without an
// ID is always kept. The result is in the order in which the documents first
// appear.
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
