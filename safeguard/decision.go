package safeguard

import (
	"context"
	jsonv2 "encoding/json/v2"
	"fmt"

	"github.com/samber/lo"

	"github.com/Tangerg/scope/core/decision"
	"github.com/Tangerg/scope/core/invocation"
	"github.com/Tangerg/scope/core/metering"
)

type DecisionMatcherConfig struct {
	Model        decision.Model
	Instructions string
	Threshold    decision.Probability
}

// DecisionMatcher screens one complete text projection. An explicit refusal
// means the matcher could not assess the text.
type DecisionMatcher struct {
	model     decision.Model
	question  decision.Question
	threshold decision.Probability
}

var _ Matcher = (*DecisionMatcher)(nil)

func NewDecisionMatcher(config DecisionMatcherConfig) (*DecisionMatcher, error) {
	if lo.IsNil(config.Model) {
		return nil, fmt.Errorf("safeguard: decision model is required")
	}
	if err := config.Threshold.Validate(); err != nil {
		return nil, fmt.Errorf("safeguard: invalid decision threshold: %w", err)
	}
	question := decision.Question{Name: "block", Instructions: config.Instructions, Predicate: &decision.PredicateQuestion{}}
	if err := question.Validate(); err != nil {
		return nil, fmt.Errorf("safeguard: decision question: %w", err)
	}
	return &DecisionMatcher{model: config.Model, question: question, threshold: config.Threshold}, nil
}

func (d *DecisionMatcher) Match(ctx context.Context, text string) (Match, error) {
	if err := ctx.Err(); err != nil {
		return Match{}, &invocation.Failure{Kind: invocation.FailureNotExecuted, Cause: err}
	}
	input, err := jsonv2.Marshal(text)
	if err != nil {
		return Match{}, &invocation.Failure{Kind: invocation.FailureNotExecuted, Cause: err}
	}
	request, err := decision.NewRequest(input, []decision.Question{d.question})
	if err != nil {
		return Match{}, &invocation.Failure{Kind: invocation.FailureNotExecuted, Cause: err}
	}
	response, err := d.model.Call(ctx, request)
	err = metering.RecordCall(ctx, metering.DecisionCall("", response), err)
	if err != nil {
		return Match{}, err
	}
	if err := response.ValidateFor(request); err != nil {
		return Match{}, &invocation.Failure{Kind: invocation.FailureFailed, Cause: err}
	}
	answer := response.First()
	if answer.Refusal != nil {
		return Match{}, &invocation.Failure{Kind: invocation.FailureFailed, Cause: fmt.Errorf("safeguard: model refused the screening question")}
	}
	return Match{Found: *answer.Predicate >= d.threshold}, nil
}
