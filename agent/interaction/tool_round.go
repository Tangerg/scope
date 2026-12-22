package interaction

import (
	"context"
	"fmt"
	"slices"

	"github.com/Tangerg/scope/agent/internal/strategy/awaited"
	"github.com/Tangerg/scope/agent/internal/strategy/child"
	"github.com/Tangerg/scope/agent/run"
	"github.com/Tangerg/scope/core/chat"
)

// toolCallRound is a proposal with calls in flight. Results answers the calls
// before the open window, which holds either Tools in Batch or children in
// Delegates; a round without an open window never outlives its Step.
type toolCallRound struct {
	Response  *chat.Response   `json:"response"`
	Results   []toolCallResult `json:"results,omitempty"`
	Batch     callBatch        `json:"batch,omitzero"`
	Delegates child.Group      `json:"delegates,omitzero"`
	calls     []proposedCall
}

// nextWindow derives the calls after Results that run together from the
// proposal and bound scheduling policies, so recovery rebuilds the open window.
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
	window, err := t.nextWindow(ctx, definition)
	if err != nil {
		return err
	}
	if window[0].child != nil {
		return t.restoreDelegates(ctx, definition, window, point)
	}
	if t.Delegates.Len() != 0 {
		return ErrInvalidExecutionState
	}
	t.Batch.window = window
	return t.Batch.validate(ctx, definition, point)
}

func (t *toolCallRound) restoreDelegates(ctx context.Context, definition *definition, window []proposedCall, point run.RestorePoint) error {
	if t.Delegates.Len() != len(window) || len(t.Batch.Invocations) != 0 {
		return ErrInvalidExecutionState
	}
	if err := awaited.None(point, ErrInvalidExecutionState); err != nil {
		return err
	}
	if err := t.Delegates.Bind(ctx, point.Process(), func(index int) (run.ChildKey, error) { return window[index].child.Key, nil }); err != nil {
		return fmt.Errorf("%w: %w", ErrInvalidExecutionState, err)
	}
	// The Step that received the last answer already collected them.
	if t.Delegates.Open() == 0 {
		return ErrInvalidExecutionState
	}
	for index, delegated := range t.Delegates.All() {
		if !delegated.Done() {
			continue
		}
		result, err := delegateResult(delegated)
		if err == nil {
			err = definition.validateCallResult(window[index].Name, result, "")
		}
		if err != nil {
			return fmt.Errorf("%w: delegate result: %w", ErrInvalidExecutionState, err)
		}
	}
	return nil
}

func (t *toolCallRound) startDelegates(ctx context.Context, parent run.ProcessID, window []proposedCall) ([]run.Effect, error) {
	effects := make([]run.Effect, len(window))
	for index, call := range window {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		var err error
		if effects[index], err = t.Delegates.Start(parent, *call.child); err != nil {
			return nil, err
		}
	}
	return effects, nil
}

func (t *toolCallRound) finishDelegates() error {
	t.Results = slices.Grow(t.Results, t.Delegates.Len())
	for _, delegated := range t.Delegates.All() {
		result, err := delegateResult(delegated)
		if err != nil {
			return err
		}
		t.Results = append(t.Results, result)
	}
	t.Delegates = child.Group{}
	return nil
}

func (t *toolCallRound) finishBatch() {
	t.Results = slices.Grow(t.Results, len(t.Batch.Invocations))
	for _, invocation := range t.Batch.Invocations {
		result := invocation.progress.(*toolCallResult)
		t.Results = append(t.Results, *result)
	}
	t.Batch = callBatch{}
}
