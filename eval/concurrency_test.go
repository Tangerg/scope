package eval

import (
	"context"
	"errors"
	"slices"
	"testing"
	"testing/synctest"
	"time"
)

func TestRunBoundedStartsNoWorkAfterAFailure(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		failure := errors.New("first item failed")
		var started []int
		err := runBounded(t.Context(), 3, 1, func(_ context.Context, index int) error {
			started = append(started, index)
			time.Sleep(time.Second)
			return failure
		})
		if !errors.Is(err, failure) || !slices.Equal(started, []int{0}) {
			t.Fatalf("started %v, error %v", started, err)
		}
	})
}
