package web

import (
	"context"
	"fmt"

	toolcontract "github.com/Tangerg/scope/core/tool"
)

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
