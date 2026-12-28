package chat

import (
	"context"
	"errors"
	"fmt"

	"github.com/samber/lo"

	"github.com/Tangerg/scope/core/chat"
	"github.com/Tangerg/scope/core/chatclient"
	"github.com/Tangerg/scope/core/invocation"
	"github.com/Tangerg/scope/core/metering"
	"github.com/Tangerg/scope/rag"
)

const (
	promptVariableDocuments = "Documents"
	promptVariableHistory   = "History"
	promptVariableNumber    = "Number"
	promptVariableQuery     = "Query"
	promptVariableTarget    = "Target"
)

// ErrEmptyModelOutput reports that a model wrote text that is not a valid
// [rag.Query].
var ErrEmptyModelOutput = errors.New("rag: model returned empty query text")

func queryFromModel(text string) (rag.Query, error) {
	updated, err := rag.NewQuery(text)
	if err != nil {
		return rag.Query{}, fmt.Errorf("%w: %w", ErrEmptyModelOutput, err)
	}
	return updated, nil
}

type modelPrompt[T any] struct {
	client   chatclient.Client
	format   chatclient.Format[T]
	template *chatclient.Template
}

func newModelPrompt[T any](
	model chat.Model,
	format chatclient.Format[T],
	template *chatclient.Template,
	fallback string,
	required ...string,
) (modelPrompt[T], error) {
	if !lo.IsNil(model) {
		next := model
		model = chat.ModelFunc(func(ctx context.Context, request *chat.Request) (*chat.Response, error) {
			response, err := next.Call(ctx, request)
			return response, metering.FromContext(ctx).RecordChat(metering.Retrieval, "", response, err)
		})
	}
	client, err := chatclient.New(model)
	if err != nil {
		return modelPrompt[T]{}, err
	}
	template, err = resolvePromptTemplate(template, fallback, required...)
	if err != nil {
		return modelPrompt[T]{}, err
	}
	return modelPrompt[T]{client: client, format: format, template: template}, nil
}

func resolvePromptTemplate(current *chatclient.Template, fallback string, required ...string) (*chatclient.Template, error) {
	if current == nil {
		var err error
		current, err = chatclient.ParseTemplate(fallback)
		if err != nil {
			return nil, err
		}
	}
	if err := current.Require(required...); err != nil {
		return nil, err
	}
	return current, nil
}

func (m modelPrompt[T]) call(ctx context.Context, data any, options chat.Options) (T, error) {
	var zero T
	if ctxErr := ctx.Err(); ctxErr != nil {
		return zero, &invocation.Failure{Kind: invocation.FailureNotExecuted, Cause: ctxErr}
	}
	message, err := m.template.UserMessage(data)
	if err != nil {
		return zero, &invocation.Failure{Kind: invocation.FailureNotExecuted, Cause: err}
	}
	output, err := m.client.Output(ctx, &chat.Request{Messages: []chat.Message{message}, Options: options}, m.format)
	if err != nil {
		return zero, err
	}
	if ctxErr := ctx.Err(); ctxErr != nil {
		return zero, ctxErr
	}
	return output, nil
}
