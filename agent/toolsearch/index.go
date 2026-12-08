package toolsearch

import (
	"context"
	"slices"

	"github.com/Tangerg/scope/agent/interaction"
)

const defaultSearchLimit = 8

// A snapshot belongs to its exact candidate projection. Only one caller pays
// for a rebuild, and other callers can abandon the wait independently.
type directoryIndex[T any] struct {
	gate       chan struct{}
	candidates []interaction.ToolCandidate
	value      T
}

func newDirectoryIndex[T any]() *directoryIndex[T] {
	return &directoryIndex[T]{gate: make(chan struct{}, 1)}
}

func (d *directoryIndex[T]) load(ctx context.Context, candidates []interaction.ToolCandidate, build func(context.Context, []interaction.ToolCandidate) (T, error)) (T, error) {
	if d == nil {
		return build(ctx, candidates)
	}
	select {
	case d.gate <- struct{}{}:
		defer func() { <-d.gate }()
	case <-ctx.Done():
		var zero T
		return zero, ctx.Err()
	}
	if err := ctx.Err(); err != nil {
		var zero T
		return zero, err
	}
	if d.candidates != nil && slices.Equal(candidates, d.candidates) {
		return d.value, nil
	}
	value, err := build(ctx, candidates)
	if err == nil {
		d.candidates, d.value = slices.Clone(candidates), value
	}
	return value, err
}

func (d *directoryIndex[T]) clear() {
	if d != nil {
		d.gate <- struct{}{}
		var zero T
		d.candidates, d.value = nil, zero
		<-d.gate
	}
}
