package decision_test

import (
	"context"
	"fmt"
	"strings"

	"github.com/Tangerg/scope/core/chat"
	coredecision "github.com/Tangerg/scope/core/decision"
	"github.com/Tangerg/scope/eval/decision"
)

func ExampleCompare() {
	samples := []decision.Sample{
		{Request: predicateCase(`{"status":"arrived","urgent":true}`), Label: true},
		{Request: predicateCase(`{"status":"arrived","urgent":false}`), Label: false},
		{Request: predicateCase(`{"status":"redacted"}`), Label: true},
	}
	model := coredecision.ModelFunc(func(_ context.Context, request *coredecision.Request) (*coredecision.Response, error) {
		answer := coredecision.Answer{Name: "urgent"}
		switch {
		case strings.Contains(string(request.Input), "redacted"):
			answer.Refusal = &coredecision.Refusal{Reason: "Cannot inspect redacted data"}
		case strings.Contains(string(request.Input), "true"):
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
			Message:      new(chat.NewAssistantMessage(chat.NewTextPart(fmt.Sprintf(`{"probability":%g}`, probability)))),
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

func predicateCase(document string) *coredecision.Request {
	return &coredecision.Request{
		Input:     []byte(document),
		Questions: []coredecision.Question{{Name: "urgent", Instructions: "Does this document indicate urgency?", Predicate: &coredecision.PredicateQuestion{}}},
	}
}
