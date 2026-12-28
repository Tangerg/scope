package decision_test

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"

	"github.com/Tangerg/scope/core/chat"
	"github.com/Tangerg/scope/core/decision"
	"github.com/Tangerg/scope/core/invocation"
	"github.com/Tangerg/scope/core/metering"
	evaldecision "github.com/Tangerg/scope/eval/decision"
)

func ExampleCompare() {
	samples := []evaldecision.Sample{
		{Request: predicateCase(`{"status":"arrived","urgent":true}`), Label: true},
		{Request: predicateCase(`{"status":"arrived","urgent":false}`), Label: false},
		{Request: predicateCase(`{"status":"redacted"}`), Label: true},
	}
	model := decision.ModelFunc(func(_ context.Context, request decision.Request) (*decision.Response, error) {
		answer := decision.Answer{Name: "urgent"}
		input := string(request.Input())
		switch {
		case strings.Contains(input, "redacted"):
			answer.Refusal = &decision.Refusal{Reason: "Cannot inspect redacted data"}
		case strings.Contains(input, "true"):
			answer.Predicate = new(decision.Probability(.9))
		default:
			answer.Predicate = new(decision.Probability(.1))
		}
		return &decision.Response{Answers: []decision.Answer{answer}}, nil
	})
	baseline := chat.ModelFunc(func(_ context.Context, request *chat.Request) (*chat.Response, error) {
		probability := .6
		if strings.Contains(request.Messages[1].Text(), "false") {
			probability = .4
		}
		return &chat.Response{Message: new(chat.NewAssistantMessage(chat.NewTextPart(fmt.Sprintf(`{"answers":[{"name":"urgent","predicate":%g,"choice":null,"score":null,"refusal":null}]}`, probability)))),
			FinishReason: chat.FinishReasonStop}, nil
	})
	report, err := evaldecision.Compare(context.Background(), evaldecision.Config{Model: model, Baseline: baseline, Threshold: .5, Bins: 5}, samples)
	if err != nil {
		panic(err)
	}
	fmt.Printf("Paired cases %d, decision refusals %d\n", report.Paired, report.Decision.Refused)
	fmt.Printf("Brier score %.2f and %.2f\n", *report.DecisionPairedBrier, *report.ChatPairedBrier)
	// Output:
	// Paired cases 2, decision refusals 1
	// Brier score 0.01 and 0.16
}

func predicateCase(document string) decision.Request {
	request, err := decision.NewRequest([]byte(document), []decision.Question{{Name: "urgent", Instructions: "Does this document indicate urgency?", Predicate: &decision.PredicateQuestion{}}})
	if err != nil {
		panic(err)
	}
	return request
}

func TestCompareSeparatesWrongAnswersRefusalsAndObservedCost(t *testing.T) {
	samples := []evaldecision.Sample{
		{Request: predicateCase(`"false positive"`), Label: false},
		{Request: predicateCase(`"false negative"`), Label: true},
		{Request: predicateCase(`"unreadable"`), Label: true},
	}
	for i := range samples {
		samples[i].Request.Options.Model = "native"
	}
	model := decision.ModelFunc(func(_ context.Context, request decision.Request) (*decision.Response, error) {
		answer := decision.Answer{Name: "urgent"}
		if request.Options.Model != "native" {
			t.Fatal("native model lost its selector")
		}
		switch string(request.Input()) {
		case `"false positive"`:
			answer.Predicate = new(decision.Probability(0.5))
		case `"false negative"`:
			answer.Predicate = new(decision.Probability(0))
		default:
			answer.Refusal = &decision.Refusal{}
		}
		return decision.NewResponse([]decision.Answer{answer}, nil)
	})
	baseline := chat.ModelFunc(func(_ context.Context, request *chat.Request) (*chat.Response, error) {
		if request.Options.Model != "" {
			t.Fatal("native model selector reached the chat binding")
		}
		body := `{"answers":[{"name":"urgent","predicate":1,"choice":null,"score":null,"refusal":null}]}`
		if strings.Contains(request.Messages[1].Text(), "unreadable") {
			body = "incomplete"
		}
		message := chat.NewAssistantMessage(chat.NewTextPart(body))
		return chat.NewResponse(&message, chat.FinishReasonStop,
			&chat.ResponseMetadata{Usage: &chat.Usage{OutputTokens: 7, ReasoningTokens: new(int64(3))}})
	})
	result, err := evaldecision.Compare(t.Context(), evaldecision.Config{Model: model, Baseline: baseline, Threshold: 0.5, Bins: 4}, samples)
	if err != nil {
		t.Fatal(err)
	}
	d, c := result.Decision, result.Chat
	if d.FalsePositives != 1 || d.FalseNegatives != 1 || d.Correct() != 0 || d.Answered() != 2 || d.Refused != 1 || d.Failed != 0 ||
		c.TruePositives != 1 || c.FalsePositives != 1 || c.Answered() != 2 || c.Refused != 0 || c.Failed != 1 || result.Paired != 2 {
		t.Fatalf("unexpected comparison: %+v", result)
	}
	if len(c.Usage) != 3 || c.Usage[2].Counts.Output != metering.Reported(7) ||
		c.Usage[2].Counts.Reasoning != metering.Reported(3) {
		t.Fatalf("missing cost of malformed output: %+v", c.Usage)
	}
}

func TestCompareCountsDeclinesWithoutChargingEitherModel(t *testing.T) {
	for _, kind := range []invocation.FailureKind{invocation.FailureNotExecuted, invocation.FailureFailed, invocation.FailureUnknown} {
		failure := &invocation.Failure{Kind: kind, Cause: errors.New("no answer")}
		config := evaldecision.Config{
			Model:     decision.ModelFunc(func(context.Context, decision.Request) (*decision.Response, error) { return nil, failure }),
			Baseline:  chat.ModelFunc(func(context.Context, *chat.Request) (*chat.Response, error) { return nil, failure }),
			Threshold: .5, Bins: 5,
		}
		result, err := evaldecision.Compare(t.Context(), config, []evaldecision.Sample{{Request: predicateCase(`{"urgent":true}`)}})
		if err != nil {
			t.Fatal(err)
		}
		expected := 1
		if kind == invocation.FailureNotExecuted {
			expected = 0
		}
		for _, sample := range []evaldecision.Calibration{result.Decision, result.Chat} {
			if sample.Failed != 1 || len(sample.Usage) != expected {
				t.Errorf("outcome %q: %+v", kind, sample)
			}
		}
	}
}
