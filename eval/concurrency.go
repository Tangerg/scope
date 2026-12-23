package eval

import (
	"cmp"
	"context"
	"errors"

	"golang.org/x/sync/errgroup"
)

func maxConcurrency(configured, fallback int) (int, error) {
	if configured < 0 {
		return 0, errors.New("maximum concurrency must not be negative")
	}
	return cmp.Or(configured, fallback), nil
}

func runBounded(ctx context.Context, count, limit int, work func(context.Context, int) error) error {
	group, groupContext := errgroup.WithContext(ctx)
	group.SetLimit(min(count, limit))
	for index := range count {
		if groupContext.Err() != nil {
			break
		}
		group.Go(func() error {
			if groupContext.Err() != nil {
				return nil
			}
			return work(groupContext, index)
		})
	}
	return group.Wait()
}
