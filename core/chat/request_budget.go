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

// Check measures the final request, including its messages, media, tools and
// output format. An explicit per-request output limit can increase the reserve.
func (r RequestBudget) Check(ctx context.Context, request *Request) error {
	if !r.Valid() {
		return fmt.Errorf("%w: request budget is not configured", ErrInvalidOptions)
	}
	if err := request.Validate(); err != nil {
		return err
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	reserve := r.config.OutputReserve
	if request.Options.MaxOutputTokens != nil {
		reserve = max(reserve, *request.Options.MaxOutputTokens)
	}
	if reserve >= r.config.ContextTokens {
		return fmt.Errorf("%w: output reserve %d leaves no input space in %d tokens", ErrContextLimit, reserve, r.config.ContextTokens)
	}
	input, err := r.config.Counter.CountInputTokens(ctx, request)
	if err != nil {
		return err
	}
	if input < 0 {
		return fmt.Errorf("%w: token counter returned a negative input count", ErrInvalidResponse)
	}
	if limit := r.config.ContextTokens - reserve; input > limit {
		return fmt.Errorf("%w: input uses %d tokens with %d available", ErrContextLimit, input, limit)
	}
	return ctx.Err()
}
