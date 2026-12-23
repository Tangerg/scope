package chatclient

import (
	"context"
	"errors"
	"fmt"

	"github.com/samber/lo"

	"github.com/Tangerg/scope/core/chat"
	"github.com/Tangerg/scope/core/invocation"
)

var (
	ErrNilModel      = errors.New("chatclient: nil model")
	ErrInvalidClient = errors.New("chatclient: uninitialized client")
)

// Client calls a chat model with a validated copy of every request. It is as
// safe for concurrent use as the model. Compose middleware with [chat.Wrap]
// before New.
type Client struct {
	model chat.Model
}

func New(model chat.Model) (Client, error) {
	if lo.IsNil(model) {
		return Client{}, ErrNilModel
	}
	return Client{model: model}, nil
}

// Output asks the provider to enforce format and decodes the text of a response
// that stopped naturally; any other response is an [OutputCompletionError]. It
// neither repairs JSON nor adds format instructions to the prompt.
func (c Client) Output[T any](ctx context.Context, req *chat.Request, format Format[T]) (T, error) {
	var zero T
	if !c.valid() {
		return zero, &invocation.Failure{Kind: invocation.FailureNotExecuted, Cause: ErrInvalidClient}
	}
	if err := format.validate(); err != nil {
		return zero, &invocation.Failure{Kind: invocation.FailureNotExecuted, Cause: err}
	}
	contract := format.Contract()
	response, err := c.callWithFormat(ctx, req, &contract)
	if err != nil {
		return zero, err
	}
	return format.decodeResponse(response)
}

func (c Client) Call(ctx context.Context, req *chat.Request) (*chat.Response, error) {
	if !c.valid() {
		return nil, &invocation.Failure{Kind: invocation.FailureNotExecuted, Cause: ErrInvalidClient}
	}
	return c.callWithFormat(ctx, req, nil)
}

func (c Client) callWithFormat(ctx context.Context, req *chat.Request, format *chat.OutputFormat) (*chat.Response, error) {
	prepared, err := prepareRequest(req, format)
	if err != nil {
		return nil, &invocation.Failure{Kind: invocation.FailureNotExecuted, Cause: err}
	}
	response, err := c.model.Call(ctx, prepared)
	if response != nil {
		err = invocation.OutputObserved.Reconcile(err)
	}
	return response, err
}

func prepareRequest(request *chat.Request, outputFormat *chat.OutputFormat) (*chat.Request, error) {
	if request == nil {
		return nil, fmt.Errorf("%w: nil request", chat.ErrInvalidRequest)
	}
	if outputFormat != nil && request.Options.OutputFormat != nil {
		return nil, fmt.Errorf("%w: request options already define output_format", ErrInvalidOutputFormat)
	}
	if err := request.Validate(); err != nil {
		return nil, err
	}
	prepared := request.Clone()
	if outputFormat != nil {
		prepared.Options.OutputFormat = outputFormat.Clone()
	}
	return prepared, nil
}

func (c Client) valid() bool { return !lo.IsNil(c.model) }
