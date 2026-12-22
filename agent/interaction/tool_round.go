package interaction

import (
	"context"
	"fmt"
	"slices"

	"github.com/Tangerg/scope/agent/run"
	"github.com/Tangerg/scope/core/chat"
)

// toolCallRound is a proposal with calls in flight. Results answers the calls
// before the active batch; a round without a batch never outlives its Step.
type toolCallRound struct {
	Response *chat.Response   `json:"response"`
	Results  []toolCallResult `json:"results,omitempty"`
	Batch    callBatch        `json:"batch"`
	calls    []proposedCall
}

// nextWindow derives the group after Results from the proposal and bound
// scheduling policies, so recovery rebuilds the window of the active batch.
func (t *toolCallRound) nextWindow(ctx context.Context, definition *definition) ([]proposedCall, error) {
	remaining := t.calls[len(t.Results):]
	if remaining[0].child != nil {
		for index := 1; index < len(remaining); index++ {
			if err := ctx.Err(); err != nil {
				return nil, err
			}
			if remaining[index].child == nil {
				return remaining[:index], nil
			}
		}
		return remaining, nil
	}
	if definition.maxConcurrentToolCalls == 1 {
		return remaining[:1], nil
	}
	count, err := definition.tools.concurrentBatchEnd(ctx, remaining)
	if err != nil {
		return nil, err
	}
	return remaining[:count], nil
}

// restore admits the response before deriving the cursor any scheduling Step uses.
func (t *toolCallRound) restore(ctx context.Context, definition *definition, sequence uint64, advertised toolNames, point run.RestorePoint) error {
	if _, err := definition.settle(resultEnvelope{ModelResult: t.Response}); err != nil {
		return fmt.Errorf("%w: model proposal: %w", ErrInvalidExecutionState, err)
	}
	if t.Response.FinishReason != chat.FinishReasonToolCalls {
		return fmt.Errorf("%w: finish reason %q does not execute tool calls", ErrInvalidExecutionState, t.Response.FinishReason)
	}
	calls, err := definition.tools.propose(t.Response.Message, advertised)
	if err != nil {
		return fmt.Errorf("%w: model proposal: %w", ErrInvalidExecutionState, err)
	}
	if len(t.Results) >= len(calls) {
		return fmt.Errorf("%w: a tool round without unanswered calls", ErrInvalidExecutionState)
	}
	t.calls = calls
	for index, result := range t.Results {
		if err = ctx.Err(); err != nil {
			return err
		}
		if err = definition.validateCallResult(calls[index].Name, result, ""); err != nil {
			return fmt.Errorf("%w: result %d: %w", ErrInvalidExecutionState, index, err)
		}
	}
	rejection, err := calls.admit(ctx, definition, sequence)
	if err != nil {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		return fmt.Errorf("%w: model proposal: %w", ErrInvalidExecutionState, err)
	}
	if rejection != "" {
		return fmt.Errorf("%w: %s", ErrInvalidExecutionState, rejection)
	}
	if t.Batch.window, err = t.nextWindow(ctx, definition); err != nil {
		return err
	}
	return t.Batch.validate(ctx, definition, point)
}

func (t *toolCallRound) finishBatch() {
	t.Results = slices.Grow(t.Results, len(t.Batch.Invocations))
	for _, invocation := range t.Batch.Invocations {
		result := invocation.progress.(*toolCallResult)
		t.Results = append(t.Results, *result)
	}
	t.Batch = callBatch{}
}
