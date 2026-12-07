package chat

import (
	"context"
	"errors"
	"fmt"

	"github.com/samber/lo"

	corechat "github.com/Tangerg/scope/core/chat"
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

// ErrEmptyModelOutput classifies a model response that [rag.Query] will not
// accept as query text, such as text that is empty or blank after trimming.
// Query owns that admission rule; this sentinel only records that the rejected
// text came from the model, so a caller can tell it apart from its own invalid
// query. Missing response text and unsuccessful completion preserve the
// chatclient errors.
var ErrEmptyModelOutput = errors.New("rag: model returned empty query text")

// queryFromModel turns model-produced text into a query. Query owns trimming
// and the non-empty rule; a response it rejects is wrapped as
// [ErrEmptyModelOutput].
func queryFromModel(text string) (rag.Query, error) {
	updated, err := rag.NewQuery(text)
	if err != nil {
		return rag.Query{}, fmt.Errorf("%w: %w", ErrEmptyModelOutput, err)
	}
	return updated, nil
}

// modelPrompt owns the common template and typed output boundary used by
// every model-backed RAG component.
type modelPrompt[T any] struct {
	client   chatclient.Client
	format   chatclient.Format[T]
	template *chatclient.Template
}

func newModelPrompt[T any](
	model corechat.Model,
	format chatclient.Format[T],
	template *chatclient.Template,
	fallback string,
	required ...string,
) (modelPrompt[T], error) {
	if !lo.IsNil(model) {
		next := model
		model = corechat.ModelFunc(func(ctx context.Context, request *corechat.Request) (*corechat.Response, error) {
			response, err := next.Call(ctx, request)
			if invocation.ClassifyFailure(err) != invocation.FailureNotExecuted {
				err = errors.Join(err, metering.Record(ctx, metering.Chat(metering.Retrieval, "", response)))
			}
			return response, err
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

func (m modelPrompt[T]) call(ctx context.Context, data any, options corechat.Options) (T, error) {
	var zero T
	if ctxErr := ctx.Err(); ctxErr != nil {
		return zero, &invocation.Failure{Kind: invocation.FailureNotExecuted, Cause: ctxErr}
	}
	message, err := m.template.UserMessage(data)
	if err != nil {
		return zero, &invocation.Failure{Kind: invocation.FailureNotExecuted, Cause: err}
	}
	output, err := m.client.Output(ctx, &corechat.Request{Messages: []corechat.Message{message}, Options: options}, m.format)
	if err != nil {
		return zero, err
	}
	if ctxErr := ctx.Err(); ctxErr != nil {
		return zero, ctxErr
	}
	return output, nil
}
