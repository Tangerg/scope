package eval

import (
	"cmp"
	"context"
	"errors"

	"golang.org/x/sync/errgroup"
)

// maxConcurrency is the one concurrency rule of composites, Suites and
// Experiments: zero selects the owner's default and a negative limit is invalid.
func maxConcurrency(configured, fallback int) (int, error) {
	if configured < 0 {
		return 0, errors.New("maximum concurrency must not be negative")
	}
	return cmp.Or(configured, fallback), nil
}

// A non-nil work error stops admission. Callers that collect independent
// failures record them in their own results and return nil.
func runBounded(ctx context.Context, count, limit int, work func(context.Context, int) error) error {
	group, groupContext := errgroup.WithContext(ctx)
	group.SetLimit(min(count, limit))
	for index := range count {
		if groupContext.Err() != nil {
			break
		}
		group.Go(func() error {
			// Go can block waiting for a slot while a sibling fails.
			if groupContext.Err() != nil {
				return nil
			}
			return work(groupContext, index)
		})
	}
	return group.Wait()
}
