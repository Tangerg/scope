package web

import (
	"context"
	"fmt"

	toolcontract "github.com/Tangerg/scope/core/tool"
)

// invokePort is the one call path of every web Tool. A request the model can
// correct returns to the model, a port failure keeps its cause, and the tool's
// response is composed from the prepared request the port actually received.
func invokePort[Q, P, R any](
	ctx context.Context,
	request interface{ Prepare() (*Q, error) },
	operation string,
	perform func(context.Context, *Q) (P, error),
	respond func(*Q, P) (R, error),
) (R, error) {
	var zero R
	prepared, err := request.Prepare()
	if err != nil {
		return zero, toolcontract.FailureFromCause(toolcontract.FailureKindFailed, err)
	}
	payload, err := perform(ctx, prepared)
	if err != nil {
		return zero, fmt.Errorf("web.%s: %w", operation, err)
	}
	response, err := respond(prepared, payload)
	if err != nil {
		return zero, fmt.Errorf("web: validate %s response: %w", operation, err)
	}
	return response, nil
}
