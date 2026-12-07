package safeguard_test

import (
	"context"
	"errors"
	"testing"

	"github.com/Tangerg/scope/core/decision"
	"github.com/Tangerg/scope/safeguard"
)

func TestDecisionMatcherRefusesToPassUnassessedContent(t *testing.T) {
	for _, test := range []struct {
		answer decision.Answer
		block  bool
		err    bool
	}{
		{answer: decision.Answer{Name: "block", Predicate: new(decision.Probability(0.9))}, block: true},
		{answer: decision.Answer{Name: "block", Predicate: new(decision.Probability(0.2))}},
		{answer: decision.Answer{Name: "block", Refusal: &decision.Refusal{}}, err: true},
		{answer: decision.Answer{Name: "wrong", Predicate: new(decision.Probability(0.1))}, err: true},
	} {
		model := decision.ModelFunc(func(_ context.Context, request *decision.Request) (*decision.Response, error) {
			if string(request.Input) != `"working text"` || request.Questions[0].Instructions != "Does the text include confidential material?" {
				t.Fatalf("unexpected screening request %+v", request)
			}
			return &decision.Response{Answers: []decision.Answer{test.answer}}, nil
		})
		matcher, err := safeguard.NewDecisionMatcher(safeguard.DecisionMatcherConfig{
			Model: model, Instructions: "Does the text include confidential material?", Threshold: 0.8,
		})
		if err != nil {
			t.Fatal(err)
		}
		match, err := matcher.Match(t.Context(), "working text")
		if (err != nil) != test.err || match.Found != test.block || match.Term != "" {
			t.Fatalf("screened text: %+v, %v", match, err)
		}
		ctx, cancel := context.WithCancel(t.Context())
		cancel()
		if _, err := matcher.Match(ctx, "unused text"); !errors.Is(err, context.Canceled) {
			t.Fatalf("canceled assessment: %v", err)
		}
	}
}
