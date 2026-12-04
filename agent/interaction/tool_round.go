package interaction

import (
	"context"
	"fmt"
	"math"

	"github.com/Tangerg/scope/core/chat"
)

type toolCallRound struct {
	Response *chat.Response   `json:"response"`
	Results  []toolCallResult `json:"results,omitempty"`
	Batch    *callBatch       `json:"batch,omitzero"`
	// The immutable response owns the proposal. Index it once on admission or restore.
	calls []chat.ToolCall
}

func (t *toolCallRound) remainingCalls() []chat.ToolCall { return t.calls[len(t.Results):] }

// batchWindow derives the next group from the proposal and bound scheduling
// policies. It is fixed for the life of the batch, including after recovery.
func (t *toolCallRound) batchWindow(ctx context.Context, definition *definition) ([]chat.ToolCall, error) {
	remaining := t.remainingCalls()
	if !executesToolCalls(t.Response.Output.FinishReason) || len(remaining) == 0 {
		return nil, fmt.Errorf("%w: no executable calls remain for a batch", ErrInvalidExecutionState)
	}
	if definition.callKind(remaining[0]) == callDelegate {
		for index := 1; index < len(remaining); index++ {
			if err := ctx.Err(); err != nil {
				return nil, err
			}
			if definition.callKind(remaining[index]) != callDelegate {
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
func (t *toolCallRound) restore(ctx context.Context, definition *definition, advertised []string) error {
	if _, err := definition.settleModelResponse(t.Response, nil); err != nil {
		return fmt.Errorf("%w: model proposal: %w", ErrInvalidExecutionState, err)
	}
	t.calls = proposedCalls(t.Response)
	if len(t.calls) == 0 || uint64(len(t.calls)) > math.MaxUint32 {
		return fmt.Errorf("%w: a tool round requires a bounded nonempty set of tool calls", ErrInvalidExecutionState)
	}
	if !opensToolRound(t.Response.Output.FinishReason) {
		return fmt.Errorf("%w: finish reason %q does not open a tool round", ErrInvalidExecutionState, t.Response.Output.FinishReason)
	}
	if err := t.validateResults(ctx, definition); err != nil {
		return err
	}
	if t.rejected() {
		return nil
	}
	if !executesToolCalls(t.Response.Output.FinishReason) {
		return fmt.Errorf("%w: truncated proposal was not rejected atomically", ErrInvalidExecutionState)
	}
	rejection, err := definition.admitProposals(ctx, t.calls, advertised)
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

func (t *toolCallRound) finishCalls(advertisedNames []string) []string {
	for _, invocation := range t.Batch.Invocations {
		advertisedNames = mergeAdvertisements(advertisedNames, invocation.Result.AdvertisedToolNames)
		// The Interaction's advertised set now owns these names.
		result := *invocation.Result
		result.AdvertisedToolNames = nil
		t.Results = append(t.Results, result)
	}
	t.Batch = nil
	return advertisedNames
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
		if len(result.AdvertisedToolNames) != 0 {
			return fmt.Errorf("%w: result %d retains advertisements the Interaction already applied", ErrInvalidExecutionState, index)
		}
		if !executesToolCalls(t.Response.Output.FinishReason) && result.Disposition != ResultRejected {
			return fmt.Errorf("%w: truncated calls can only have rejected results", ErrInvalidExecutionState)
		}
	}
	return nil
}

func (t *toolCallRound) reject(diagnostic string) {
	t.Results = append(t.Results, rejectedCallResult(diagnostic))
}
