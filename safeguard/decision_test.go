package safeguard_test

import (
	"context"
	"errors"
	"iter"
	"testing"

	"github.com/Tangerg/scope/core/chat"
	"github.com/Tangerg/scope/core/decision"
	"github.com/Tangerg/scope/core/invocation"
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
		model := decision.ModelFunc(func(_ context.Context, request decision.Request) (*decision.Response, error) {
			if string(request.Input()) != `"working text"` || request.Question(0).Instructions != "Does the text include confidential material?" {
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
		if test.err && invocation.ClassifyFailure(err) != invocation.FailureFailed {
			t.Fatalf("unusable decision response: %v", err)
		}
		ctx, cancel := context.WithCancel(t.Context())
		cancel()
		if _, err := matcher.Match(ctx, "unused text"); !errors.Is(err, context.Canceled) || invocation.ClassifyFailure(err) != invocation.FailureNotExecuted {
			t.Fatalf("canceled assessment: %v", err)
		}
	}
}

func TestDecisionScreeningOwnsInputDispatchEvidence(t *testing.T) {
	cause := errors.New("model declined dispatch")
	rejected := &invocation.Failure{Kind: invocation.FailureNotExecuted, Cause: cause}
	user := chat.NewUserMessage(chat.NewTextPart("message"))
	for _, trial := range []struct {
		name       string
		request    *chat.Request
		block      bool
		failAt     int
		failure    error
		checks     int
		generators int
		want       invocation.FailureKind
	}{
		{"invalid input", &chat.Request{Messages: []chat.Message{user, {}}}, false, 0, nil, 0, 0, invocation.FailureNotExecuted},
		{"blocked by decision", mustRequest(t, user), true, 0, nil, 1, 0, invocation.FailureFailed},
		{"generation declined after decision", mustRequest(t, user), false, 0, nil, 1, 1, invocation.FailureFailed},
		{"decision declined before dispatch", mustRequest(t, user), false, 1, rejected, 1, 0, invocation.FailureNotExecuted},
		{"decision lost", mustRequest(t, user), false, 1, cause, 1, 0, invocation.FailureFailed},
		{"second decision declined", mustRequest(t, chat.NewSystemMessage("rules"), user), false, 2, rejected, 2, 0, invocation.FailureFailed},
	} {
		for _, mode := range []string{"call", "stream"} {
			t.Run(trial.name+"/"+mode, func(t *testing.T) {
				checks, generators := 0, 0
				matcher, err := safeguard.NewDecisionMatcher(safeguard.DecisionMatcherConfig{
					Instructions: "Should this text be blocked?", Threshold: 0.5,
					Model: decision.ModelFunc(func(context.Context, decision.Request) (*decision.Response, error) {
						checks++
						if checks == trial.failAt {
							return nil, trial.failure
						}
						var probability decision.Probability
						if trial.block {
							probability = 1
						}
						return &decision.Response{Answers: []decision.Answer{{Name: "block", Predicate: &probability}}}, nil
					}),
				})
				if err != nil {
					t.Fatal(err)
				}
				middleware := mustMiddleware(t, matcher, safeguard.MiddlewareConfig{Scope: safeguard.ScopeInput})
				if mode == "call" {
					_, err = middleware.Call(chat.ModelFunc(func(context.Context, *chat.Request) (*chat.Response, error) {
						generators++
						return nil, rejected
					})).Call(t.Context(), trial.request)
				} else {
					source := chat.StreamerFunc(func(context.Context, *chat.Request) iter.Seq2[*chat.ResponseDelta, error] {
						generators++
						return func(yield func(*chat.ResponseDelta, error) bool) { yield(nil, rejected) }
					})
					for _, streamErr := range middleware.Stream(source).Stream(t.Context(), trial.request) {
						err = streamErr
					}
				}
				if invocation.ClassifyFailure(err) != trial.want || checks != trial.checks || generators != trial.generators {
					t.Fatalf("screening=%d generation=%d error=%q (%v)", checks, generators, invocation.ClassifyFailure(err), err)
				}
			})
		}
	}
}
