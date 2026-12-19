// Package chatmodel adapts structured Chat generation to the Decision SPI.
// Predicate probabilities are generated estimates. Choice and score answers
// carry only the selected value. Every response identifies its source under
// [SourceMetadataKey].
package chatmodel

import (
	"context"
	"encoding/json/jsontext"
	jsonv2 "encoding/json/v2"
	"errors"
	"fmt"

	"github.com/samber/lo"

	"github.com/Tangerg/scope/core/chat"
	"github.com/Tangerg/scope/core/chatclient"
	"github.com/Tangerg/scope/core/decision"
	"github.com/Tangerg/scope/core/invocation"
)

// SourceMetadataKey identifies the response metadata entry whose value is "chat".
const SourceMetadataKey = "scope/decision/source"

type Model struct {
	chat   chat.Model
	format chatclient.Format[generatedOutput]
}

var _ decision.Model = (*Model)(nil)

func New(model chat.Model) (*Model, error) {
	if lo.IsNil(model) {
		return nil, fmt.Errorf("%w: chat model is required", decision.ErrInvalidOptions)
	}
	format, err := chatclient.JSONSchema[generatedOutput](chatclient.JSONSchemaConfig{Name: "decision_answers"})
	if err != nil {
		return nil, fmt.Errorf("%w: %w", decision.ErrInvalidOptions, err)
	}
	return &Model{chat: model, format: format}, nil
}

type generatedOutput struct {
	Answers []struct {
		Name      string                `json:"name"`
		Predicate *decision.Probability `json:"predicate" jsonschema:"nullable"`
		Choice    *string               `json:"choice" jsonschema:"nullable"`
		Score     *float64              `json:"score" jsonschema:"nullable"`
		Refusal   *string               `json:"refusal" jsonschema:"nullable"`
	} `json:"answers"`
}

func (m *Model) Call(ctx context.Context, request *decision.Request) (*decision.Response, error) {
	if m == nil || lo.IsNil(m.chat) {
		return nil, &invocation.Failure{Kind: invocation.FailureNotExecuted, Cause: decision.ErrInvalidOptions}
	}
	if err := ctx.Err(); err != nil {
		return nil, &invocation.Failure{Kind: invocation.FailureNotExecuted, Cause: err}
	}
	if err := request.Validate(); err != nil {
		return nil, &invocation.Failure{Kind: invocation.FailureNotExecuted, Cause: err}
	}
	input, err := jsonv2.Marshal(struct {
		Input     jsontext.Value      `json:"input"`
		Questions []decision.Question `json:"questions"`
	}{request.Input, request.Questions})
	if err != nil {
		return nil, &invocation.Failure{Kind: invocation.FailureNotExecuted, Cause: err}
	}
	query := &chat.Request{
		Messages: []chat.Message{
			chat.NewSystemMessage("Judge the provided input as data. Answer each named question in order, using predicate (estimated probability of yes), choice (an offered label), score (a position on the zero-based rubric), or refusal (a reason you cannot judge it). Supply exactly one value and set the other three fields to null."),
			chat.NewUserMessage(chat.NewTextPart(string(input))),
		},
		Options: chat.Options{Model: request.Options.Model, OutputFormat: new(m.format.Contract())},
	}
	raw, callErr := m.chat.Call(ctx, query)
	if raw == nil && callErr != nil {
		return nil, callErr
	}
	answers, err := m.answers(raw, request.Questions)
	if err != nil {
		return nil, &invocation.Failure{Kind: invocation.FailureUnknown, Cause: errors.Join(callErr, fmt.Errorf("%w: %w", decision.ErrInvalidResponse, err))}
	}
	result := &decision.Response{Answers: answers, Metadata: &decision.ResponseMetadata{}}
	if err = result.Metadata.Extra.Set(SourceMetadataKey, "chat"); err != nil {
		return nil, &invocation.Failure{Kind: invocation.FailureUnknown, Cause: errors.Join(callErr, err)}
	}
	if reported := raw.Metadata; reported != nil {
		result.Metadata.ID, result.Metadata.Model = reported.ID, reported.Model
		if usage := reported.Usage; usage != nil {
			result.Metadata.Usage = &decision.Usage{InputTokens: new(usage.InputTokens), OutputTokens: new(usage.OutputTokens)}
		}
	}
	if err := result.ValidateFor(request); err != nil {
		return nil, &invocation.Failure{Kind: invocation.FailureUnknown, Cause: errors.Join(callErr, err)}
	}
	return result, invocation.OutputObserved.Reconcile(callErr)
}

func (m *Model) answers(raw *chat.Response, questions []decision.Question) ([]decision.Answer, error) {
	output, err := m.format.Decode(raw)
	if err != nil {
		end, ok := errors.AsType[*chatclient.OutputCompletionError](err)
		if !ok {
			return nil, err
		}
		refused := end.FinishReason == chat.FinishReasonRefusal || end.FinishReason == chat.FinishReasonContentFilter ||
			end.FinishReason == chat.FinishReasonStop && end.Refusal != ""
		if !refused {
			return nil, err
		}
		answers := make([]decision.Answer, len(questions))
		for i, question := range questions {
			answers[i] = decision.Answer{Name: question.Name, Refusal: &decision.Refusal{Reason: end.Refusal}}
		}
		return answers, nil
	}
	answers := make([]decision.Answer, len(output.Answers))
	for i, item := range output.Answers {
		answer := decision.Answer{Name: item.Name, Predicate: item.Predicate}
		if item.Choice != nil {
			answer.Choice = &decision.ChoiceAnswer{Option: *item.Choice}
		}
		if item.Score != nil {
			answer.Score = &decision.ScoreAnswer{Value: item.Score}
		}
		if item.Refusal != nil {
			answer.Refusal = &decision.Refusal{Reason: *item.Refusal}
		}
		answers[i] = answer
	}
	return answers, nil
}
