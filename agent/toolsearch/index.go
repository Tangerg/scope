package toolsearch

import (
	"context"
	"sync/atomic"

	"github.com/Tangerg/scope/agent/interaction"
)

const defaultSearchLimit = 8

// directoryIndex keeps the index of the latest directory; a nil one builds every
// index afresh. Clearing it detaches both the published value and its builders:
// an old builder may finish for its caller but cannot publish into the next
// generation.
type directoryIndex[T any] struct {
	current atomic.Pointer[indexGeneration[T]]
}

type indexGeneration[T any] struct {
	gate      chan struct{}
	published atomic.Pointer[directorySnapshot[T]]
}

type directorySnapshot[T any] struct {
	directory interaction.ToolDirectory
	value     T
}

func newDirectoryIndex[T any]() *directoryIndex[T] {
	d := new(directoryIndex[T])
	d.clear()
	return d
}

func (d *directoryIndex[T]) load(ctx context.Context, directory interaction.ToolDirectory, build func(context.Context, interaction.ToolDirectory) (T, error)) (T, error) {
	if d == nil {
		return build(ctx, directory)
	}
	generation := d.current.Load()
	cached := generation.published.Load()
	if cached != nil && cached.directory.Equal(directory) {
		return cached.value, nil
	}
	select {
	case generation.gate <- struct{}{}:
		defer func() { <-generation.gate }()
	case <-ctx.Done():
		var zero T
		return zero, ctx.Err()
	}
	if err := ctx.Err(); err != nil {
		var zero T
		return zero, err
	}
	if ready := generation.published.Load(); ready != nil && ready != cached && ready.directory.Equal(directory) {
		return ready.value, nil
	}
	value, err := build(ctx, directory)
	if err == nil {
		generation.published.Store(&directorySnapshot[T]{directory: directory, value: value})
	}
	return value, err
}

func (d *directoryIndex[T]) clear() {
	if d != nil {
		d.current.Store(&indexGeneration[T]{gate: make(chan struct{}, 1)})
	}
}
