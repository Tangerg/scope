package decision_test

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"

	"github.com/Tangerg/scope/core/chat"
	coredecision "github.com/Tangerg/scope/core/decision"
	"github.com/Tangerg/scope/core/invocation"
	"github.com/Tangerg/scope/core/metering"
	"github.com/Tangerg/scope/eval/decision"
)

func ExampleCompare() {
	samples := []decision.Sample{
		{Request: predicateCase(`{"status":"arrived","urgent":true}`), Label: true},
		{Request: predicateCase(`{"status":"arrived","urgent":false}`), Label: false},
		{Request: predicateCase(`{"status":"redacted"}`), Label: true},
	}
	model := coredecision.ModelFunc(func(_ context.Context, request coredecision.Request) (*coredecision.Response, error) {
		answer := coredecision.Answer{Name: "urgent"}
		input := string(request.Input())
		switch {
		case strings.Contains(input, "redacted"):
			answer.Refusal = &coredecision.Refusal{Reason: "Cannot inspect redacted data"}
		case strings.Contains(input, "true"):
			answer.Predicate = new(coredecision.Probability(.9))
		default:
			answer.Predicate = new(coredecision.Probability(.1))
		}
		return &coredecision.Response{Answers: []coredecision.Answer{answer}}, nil
	})
	baseline := chat.ModelFunc(func(_ context.Context, request *chat.Request) (*chat.Response, error) {
		probability := .6
		if strings.Contains(request.Messages[1].Text(), "false") {
			probability = .4
		}
		return &chat.Response{Output: &chat.Output{
			Message:      new(chat.NewAssistantMessage(chat.NewTextPart(fmt.Sprintf(`{"answers":[{"name":"urgent","predicate":%g,"choice":null,"score":null,"refusal":null}]}`, probability)))),
			FinishReason: chat.FinishReasonStop,
		}}, nil
	})
	report, err := decision.Compare(context.Background(), decision.Config{Model: model, Baseline: baseline, Threshold: .5, Bins: 5}, samples)
	if err != nil {
		panic(err)
	}
	fmt.Printf("Paired cases %d, decision refusals %d\n", report.Paired, report.Decision.Refused)
	fmt.Printf("Brier score %.2f and %.2f\n", *report.DecisionPairedBrier, *report.ChatPairedBrier)
	// Output:
	// Paired cases 2, decision refusals 1
	// Brier score 0.01 and 0.16
}

func predicateCase(document string) coredecision.Request {
	request, err := coredecision.NewRequest([]byte(document), []coredecision.Question{{Name: "urgent", Instructions: "Does this document indicate urgency?", Predicate: &coredecision.PredicateQuestion{}}})
	if err != nil {
		panic(err)
	}
	return request
}

func TestCompareSeparatesWrongAnswersRefusalsAndObservedCost(t *testing.T) {
	samples := []decision.Sample{
		{Request: predicateCase(`"false positive"`), Label: false},
		{Request: predicateCase(`"false negative"`), Label: true},
		{Request: predicateCase(`"unreadable"`), Label: true},
	}
	for i := range samples {
		samples[i].Request.Options.Model = "native"
	}
	model := coredecision.ModelFunc(func(_ context.Context, request coredecision.Request) (*coredecision.Response, error) {
		answer := coredecision.Answer{Name: "urgent"}
		if request.Options.Model != "native" {
			t.Fatal("native model lost its selector")
		}
		switch string(request.Input()) {
		case `"false positive"`:
			answer.Predicate = new(coredecision.Probability(0.5))
		case `"false negative"`:
			answer.Predicate = new(coredecision.Probability(0))
		default:
			answer.Refusal = &coredecision.Refusal{}
		}
		return coredecision.NewResponse([]coredecision.Answer{answer}, nil)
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
		return chat.NewResponse(&chat.Output{Message: &message, FinishReason: chat.FinishReasonStop},
			&chat.ResponseMetadata{Usage: &chat.Usage{OutputTokens: 7, ReasoningTokens: new(int64(3))}})
	})
	result, err := decision.Compare(t.Context(), decision.Config{Model: model, Baseline: baseline, Threshold: 0.5, Bins: 4}, samples)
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
		config := decision.Config{
			Model:     coredecision.ModelFunc(func(context.Context, coredecision.Request) (*coredecision.Response, error) { return nil, failure }),
			Baseline:  chat.ModelFunc(func(context.Context, *chat.Request) (*chat.Response, error) { return nil, failure }),
			Threshold: .5, Bins: 5,
		}
		result, err := decision.Compare(t.Context(), config, []decision.Sample{{Request: predicateCase(`{"urgent":true}`)}})
		if err != nil {
			t.Fatal(err)
		}
		expected := 1
		if kind == invocation.FailureNotExecuted {
			expected = 0
		}
		for _, sample := range []decision.Calibration{result.Decision, result.Chat} {
			if sample.Failed != 1 || len(sample.Usage) != expected {
				t.Errorf("outcome %q: %+v", kind, sample)
			}
		}
	}
}
