package toolsearch

import (
	"context"
	"slices"
	"sync/atomic"

	"github.com/Tangerg/scope/agent/interaction"
)

const defaultSearchLimit = 8

// Invalidation detaches the entire snapshot, including its build gate. A slow
// encoder can finish for its caller without blocking ClearIndex or publishing
// into the next snapshot.
type directoryIndex[T any] struct {
	current atomic.Pointer[directorySnapshot[T]]
}

type directorySnapshot[T any] struct {
	gate       chan struct{}
	candidates []interaction.ToolCandidate
	value      T
}

func newDirectoryIndex[T any]() *directoryIndex[T] {
	d := new(directoryIndex[T])
	d.clear()
	return d
}

func (d *directoryIndex[T]) load(ctx context.Context, candidates []interaction.ToolCandidate, build func(context.Context, []interaction.ToolCandidate) (T, error)) (T, error) {
	if d == nil {
		return build(ctx, candidates)
	}
	snapshot := d.current.Load()
	select {
	case snapshot.gate <- struct{}{}:
		defer func() { <-snapshot.gate }()
	case <-ctx.Done():
		var zero T
		return zero, ctx.Err()
	}
	if err := ctx.Err(); err != nil {
		var zero T
		return zero, err
	}
	if snapshot.candidates != nil && slices.Equal(candidates, snapshot.candidates) {
		return snapshot.value, nil
	}
	value, err := build(ctx, candidates)
	if err == nil {
		snapshot.candidates, snapshot.value = slices.Clone(candidates), value
	}
	return value, err
}

func (d *directoryIndex[T]) clear() {
	if d != nil {
		d.current.Store(&directorySnapshot[T]{gate: make(chan struct{}, 1)})
	}
}
