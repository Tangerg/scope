package interaction

import (
	"context"
	"fmt"

	"github.com/Tangerg/scope/agent/run"
)

// callBatch runs one window of tool calls that may overlap.
type callBatch struct {
	// Only calls that have acquired an Effect own recovery state. The window
	// is a view of the immutable proposal, rebuilt once when opening or restoring.
	Invocations []callInvocation `json:"invocations"`
	window      []proposedCall
}

func (c callBatch) limit(d *definition) int { return min(len(c.window), d.maxConcurrentToolCalls) }

// inPlace reports whether the call at index holds a reference scheduling could
// have given it. The first Step fills the available slots in proposal order,
// and later Steps fill freed ones in increasing order.
func (c callBatch) inPlace(index, limit int) bool {
	reference := c.Invocations[index].reference
	if index < limit {
		return reference.Step == c.Invocations[0].reference.Step && uint64(reference.Index) == uint64(index)
	}
	return uint64(reference.Index) < uint64(limit) && c.Invocations[index-1].reference.Compare(reference) < 0
}

// validate proves that scheduling could have left this batch at point, and that
// every outstanding Effect is awaited by exactly one of its calls.
func (c callBatch) validate(ctx context.Context, definition *definition, point run.RestorePoint) error {
	limit, started := c.limit(definition), len(c.Invocations)
	if started == 0 || started < limit || started > len(c.window) {
		return ErrInvalidExecutionState
	}
	// A call owns its reference and the continuation that replaced it. The value
	// tells which of them still awaits a settlement.
	owned := make(map[run.EffectPosition]bool, started)
	active, outstanding := 0, 0
	for index, invocation := range c.Invocations {
		if err := ctx.Err(); err != nil {
			return err
		}
		if !c.inPlace(index, limit) {
			return ErrInvalidExecutionState
		}
		if err := invocation.validate(definition, c.window[index].Name, limit); err != nil {
			return fmt.Errorf("%w: call %d: %w", ErrInvalidExecutionState, index, err)
		}
		if !invocation.done() {
			active++
		}
		awaited := invocation.awaited()
		if awaited.Valid() {
			outstanding++
		}
		for _, position := range [...]run.EffectPosition{invocation.reference, invocation.continuation()} {
			if _, taken := owned[position]; taken {
				return ErrInvalidExecutionState
			}
			if position.Valid() {
				owned[position] = position == awaited
			}
		}
	}
	if active == 0 || active > limit || started < len(c.window) && active < limit {
		return ErrInvalidExecutionState
	}
	for id := range point.Effects {
		if !owned[id.Position()] {
			return ErrInvalidExecutionState
		}
		outstanding--
	}
	if outstanding != 0 {
		return ErrInvalidExecutionState
	}
	return nil
}

func (c callBatch) obligations() (int, []run.Wait, error) {
	active := len(c.Invocations)
	var waits []run.Wait
	for _, invocation := range c.Invocations {
		switch progress := invocation.progress.(type) {
		case *toolCallResult:
			active--
		case *inputWait:
			wait, err := progress.wait(invocation.reference)
			if err != nil {
				return 0, nil, fmt.Errorf("%w: tool input: %w", ErrInvalidExecutionState, err)
			}
			waits = append(waits, wait)
		}
	}
	return active, waits, nil
}

// settle gives a settlement to the one call that awaits it.
func (c callBatch) settle(completion run.Completion, d *definition) (run.Failure, error) {
	settled := completion.Effect.Position()
	for index := range c.Invocations {
		if invocation := &c.Invocations[index]; invocation.awaited() == settled {
			return invocation.settle(*c.window[index].ToolCall, completion, d)
		}
	}
	return run.Failure{}, ErrInvalidProtocol
}

func (c callBatch) answer(signal run.Signal, next run.EffectID, tools toolManifest) (run.Effect, error) {
	for index, invocation := range c.Invocations {
		input, waiting := invocation.progress.(*inputWait)
		if !waiting {
			continue
		}
		effect, matched, err := input.resume(*c.window[index].ToolCall, invocation.reference.ID(next.Process), signal, tools)
		if err != nil {
			return run.Effect{}, err
		}
		if matched {
			c.Invocations[index].progress = resumedCall{position: next.Position()}
			return effect, nil
		}
	}
	return run.Effect{}, ErrInvalidProtocol
}
