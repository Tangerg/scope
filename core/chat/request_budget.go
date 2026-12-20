package chat

import (
	"context"
	"errors"
	"fmt"

	"github.com/samber/lo"
)

var ErrContextLimit = errors.New("chat: request exceeds context limit")

// InputTokenCounter measures a complete request using the same projection as
// the model's call. Counting may perform provider I/O.
type InputTokenCounter interface {
	CountInputTokens(ctx context.Context, request *Request) (int64, error)
}

type RequestBudgetConfig struct {
	Counter       InputTokenCounter
	ContextTokens int64
	OutputReserve int64
}

// RequestBudget checks input against a context limit with room for output.
type RequestBudget struct{ config RequestBudgetConfig }

func NewRequestBudget(config RequestBudgetConfig) (RequestBudget, error) {
	if lo.IsNil(config.Counter) || config.OutputReserve <= 0 || config.ContextTokens <= config.OutputReserve {
		return RequestBudget{}, fmt.Errorf("%w: budget requires a counter and a positive output reserve smaller than the context", ErrInvalidOptions)
	}
	return RequestBudget{config: config}, nil
}

func (r RequestBudget) Valid() bool { return r.config.Counter != nil }

// ContextLimitError describes a request that a configured budget rejected.
// It is a result of checking the request, never a counter failure.
type ContextLimitError struct{ detail string }

func (c *ContextLimitError) Error() string { return ErrContextLimit.Error() + ": " + c.detail }

func (c *ContextLimitError) Unwrap() error { return ErrContextLimit }

// Check measures the final request, including its messages, media, tools and
// output format. An explicit per-request output limit can increase the reserve.
// A nil limit and nil error admit the request. Only a non-nil limit permits
// reduction. An error means no decision was possible, even if a provider
// reports its own context limit. The counter receives an independent request.
func (r RequestBudget) Check(ctx context.Context, request *Request) (limit *ContextLimitError, err error) {
	if !r.Valid() {
		return nil, fmt.Errorf("%w: request budget is not configured", ErrInvalidOptions)
	}
	if err = request.Validate(); err != nil {
		return nil, err
	}
	if err = ctx.Err(); err != nil {
		return nil, err
	}
	reserve := r.config.OutputReserve
	if request.Options.MaxOutputTokens != nil {
		reserve = max(reserve, *request.Options.MaxOutputTokens)
	}
	available := r.config.ContextTokens - reserve
	if available <= 0 {
		return &ContextLimitError{detail: fmt.Sprintf("output reserve %d leaves no input space in %d tokens", reserve, r.config.ContextTokens)}, nil
	}
	input, err := r.config.Counter.CountInputTokens(ctx, request.Clone())
	if err != nil {
		return nil, err
	}
	if input < 0 {
		return nil, fmt.Errorf("%w: token counter returned a negative input count", ErrInvalidResponse)
	}
	if err = ctx.Err(); err != nil {
		return nil, err
	}
	if input > available {
		return &ContextLimitError{detail: fmt.Sprintf("input uses %d tokens with %d available", input, available)}, nil
	}
	return nil, nil
}
