package interaction

import (
	"context"
	"fmt"
	"slices"

	"github.com/Tangerg/scope/core/chat"
)

type toolCallRound struct {
	Response *chat.Response   `json:"response"`
	Results  []toolCallResult `json:"results,omitempty"`
	Batch    *callBatch       `json:"batch,omitzero"`
	calls    []proposedCall
}

// batchWindow derives the next group from the proposal and bound scheduling
// policies. It is fixed for the life of the batch, including after recovery.
func (t *toolCallRound) batchWindow(ctx context.Context, definition *definition) ([]proposedCall, error) {
	remaining := t.calls[len(t.Results):]
	if len(remaining) == 0 {
		return nil, fmt.Errorf("%w: no executable calls remain for a batch", ErrInvalidExecutionState)
	}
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
func (t *toolCallRound) restore(ctx context.Context, definition *definition, sequence uint64, advertised toolNames) error {
	if _, err := definition.settleModelResponse(t.Response, nil, nil); err != nil {
		return fmt.Errorf("%w: model proposal: %w", ErrInvalidExecutionState, err)
	}
	calls, err := definition.tools.propose(t.Response.Message, advertised)
	if err != nil {
		return fmt.Errorf("%w: model proposal: %w", ErrInvalidExecutionState, err)
	}
	t.calls = calls
	if len(t.calls) == 0 {
		return fmt.Errorf("%w: a tool round requires at least one tool call", ErrInvalidExecutionState)
	}
	if !opensToolRound(t.Response.FinishReason) {
		return fmt.Errorf("%w: finish reason %q does not open a tool round", ErrInvalidExecutionState, t.Response.FinishReason)
	}
	if err = t.validateResults(ctx, definition); err != nil {
		return err
	}
	if t.rejected() {
		return nil
	}
	if !executesToolCalls(t.Response.FinishReason) {
		return fmt.Errorf("%w: truncated proposal was not rejected atomically", ErrInvalidExecutionState)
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
	return nil
}

func (t *toolCallRound) answered() bool { return len(t.Results) == len(t.calls) }

func (t *toolCallRound) rejected() bool {
	if !t.answered() {
		return false
	}
	for _, result := range t.Results {
		if result.Disposition != ResultRejected {
			return false
		}
	}
	return true
}

// opensToolRound reports whether a response that requested tool calls opens a
// round for them: a tool_calls finish executes them, while a length finish
// truncated them, so the round only rejects them.
func opensToolRound(finish chat.FinishReason) bool {
	return executesToolCalls(finish) || finish == chat.FinishReasonLength
}

func executesToolCalls(finish chat.FinishReason) bool { return finish == chat.FinishReasonToolCalls }

func (t *toolCallRound) finishCalls() {
	t.Results = slices.Grow(t.Results, len(t.Batch.Invocations))
	for _, invocation := range t.Batch.Invocations {
		result := invocation.progress.(*toolCallResult)
		t.Results = append(t.Results, *result)
	}
	t.Batch = nil
}

func (t *toolCallRound) validateResults(ctx context.Context, definition *definition) error {
	if len(t.Results) > len(t.calls) {
		return fmt.Errorf("%w: Tool results exceed calls", ErrInvalidExecutionState)
	}
	for index, result := range t.Results {
		if err := ctx.Err(); err != nil {
			return err
		}
		if err := definition.validateCallResult(t.calls[index].Name, result, ""); err != nil {
			return fmt.Errorf("%w: result %d: %w", ErrInvalidExecutionState, index, err)
		}
	}
	return nil
}
