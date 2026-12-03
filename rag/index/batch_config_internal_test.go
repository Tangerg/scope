package index

import (
	"context"
	"errors"
	"math"
	"reflect"
	"testing"

	"github.com/Tangerg/scope/core/tokenizer"
)

type costFunc func(context.Context, string) (int, error)

func (c costFunc) CountText(ctx context.Context, text string) (int, error) { return c(ctx, text) }

func mustLimit(t *testing.T, maximum int, counter tokenizer.TextCounter) tokenizer.Limit {
	t.Helper()
	limit, err := tokenizer.NewLimit(maximum, counter)
	if err != nil {
		t.Fatal(err)
	}
	return limit
}

func TestBatchLimitsNeverWrapOrLoseAnItem(t *testing.T) {
	input := []string{"A", "B", "zero", "C"}
	cost := costFunc(func(_ context.Context, s string) (int, error) {
		switch s {
		case "B":
			return math.MaxInt, nil
		case "zero":
			return 0, nil
		default:
			return 1, nil
		}
	})
	groups, err := (BatchConfig{Tokens: mustLimit(t, math.MaxInt, cost), MaxItems: 2}).batches(t.Context(), input)
	if err != nil || !reflect.DeepEqual(groups, [][]string{{"A"}, {"B", "zero"}, {"C"}}) {
		t.Fatalf("groups=%v err=%v", groups, err)
	}
	cause := errors.New("counter offline")
	partial, err := (BatchConfig{Tokens: mustLimit(t, 2, costFunc(func(_ context.Context, s string) (int, error) {
		if s == "C" {
			return 0, cause
		}
		return 2, nil
	}))}).batches(t.Context(), input)
	if partial != nil || !errors.Is(err, cause) {
		t.Fatalf("partial output=%v err=%v", partial, err)
	}
}

func TestOversizedTextOrCancellationPublishesNoGroups(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	groups, err := (BatchConfig{MaxItems: 1}).batches(ctx, []string{"first", "second"})
	if groups != nil || !errors.Is(err, context.Canceled) {
		t.Fatalf("canceled batch: %v %v", groups, err)
	}
	oversized := BatchConfig{Tokens: mustLimit(t, 1, costFunc(func(context.Context, string) (int, error) { return 2, nil }))}
	if groups, err := oversized.batches(t.Context(), []string{"one"}); groups != nil || err == nil {
		t.Fatalf("oversized text admitted: %v %v", groups, err)
	}
}
