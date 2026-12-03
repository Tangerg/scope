package tokenizer_test

import (
	"context"
	"errors"
	"testing"

	"github.com/Tangerg/scope/core/tokenizer"
)

type costFunc func(context.Context, string) (int, error)

func (c costFunc) CountText(ctx context.Context, text string) (int, error) { return c(ctx, text) }

func TestLimitRejectsUnpairedBoundsAndNegativeCounts(t *testing.T) {
	var nilCounter costFunc
	free := costFunc(func(context.Context, string) (int, error) { return 0, nil })
	for _, limit := range []struct {
		maximum int
		counter tokenizer.TextCounter
	}{{-1, free}, {0, free}, {1, nil}, {1, nilCounter}} {
		if _, err := tokenizer.NewLimit(limit.maximum, limit.counter); !errors.Is(err, tokenizer.ErrInvalidLimit) {
			t.Fatalf("NewLimit(%d, %v) error = %v", limit.maximum, limit.counter, err)
		}
	}
	limit, err := tokenizer.NewLimit(1, costFunc(func(context.Context, string) (int, error) { return -1, nil }))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := limit.Count(t.Context(), "one"); !errors.Is(err, tokenizer.ErrInvalidLimit) {
		t.Fatalf("negative count error = %v", err)
	}
}

func TestLimitCountsOnlyWhenBounded(t *testing.T) {
	calls := 0
	counter := costFunc(func(_ context.Context, text string) (int, error) {
		calls++
		return len(text), nil
	})
	var unbounded tokenizer.Limit
	if tokens, err := unbounded.Count(t.Context(), "ignored"); tokens != 0 || err != nil || unbounded.Bounded() || calls != 0 {
		t.Fatalf("unbounded count = %d, %v after %d calls", tokens, err, calls)
	}
	limit, err := tokenizer.NewLimit(4, counter)
	if err != nil {
		t.Fatal(err)
	}
	tokens, err := limit.Count(t.Context(), "abc")
	if tokens != 3 || err != nil || limit.Max() != 4 || calls != 1 {
		t.Fatalf("bounded count = %d, %v, max %d after %d calls", tokens, err, limit.Max(), calls)
	}
	cause := errors.New("vocabulary offline")
	failing, err := tokenizer.NewLimit(1, costFunc(func(context.Context, string) (int, error) { return 0, cause }))
	if err != nil {
		t.Fatal(err)
	}
	if _, err = failing.Count(t.Context(), "one"); !errors.Is(err, cause) {
		t.Fatalf("counter failure = %v", err)
	}
}
