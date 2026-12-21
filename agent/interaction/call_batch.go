package interaction

import (
	"context"
	"fmt"
	"slices"

	"github.com/Tangerg/scope/agent/run"
)

type callBatch struct {
	// Only calls that have acquired an Effect own recovery state. The window
	// is a view of the immutable proposal, rebuilt once when opening or restoring.
	Invocations []callInvocation `json:"invocations"`
	window      []proposedCall
}

func (c callBatch) limit(d *definition) int {
	if c.window[0].child != nil {
		return len(c.window)
	}
	return min(len(c.window), d.maxConcurrentToolCalls)
}

// The first Step fills the available slots in proposal order. Later Steps
// can mix continuations with new declarations, still in increasing order.
func (c callBatch) declared(position run.EffectPosition) (int, bool) {
	if position.Step == c.Invocations[0].reference.Step {
		index := int(position.Index)
		return index, uint64(position.Index) < uint64(len(c.Invocations)) && c.Invocations[index].reference == position
	}
	return slices.BinarySearchFunc(c.Invocations, position, func(invocation callInvocation, target run.EffectPosition) int {
		return invocation.reference.Compare(target)
	})
}

func (c callBatch) pending(position run.EffectPosition) (int, bool) {
	if index, found := c.declared(position); found {
		return index, c.Invocations[index].progress == nil
	}
	for index, invocation := range c.Invocations {
		if resumed, ok := invocation.progress.(resumedCall); ok && resumed.position == position {
			return index, true
		}
	}
	return 0, false
}

// A continuation follows its own reference. It can collide only with another
// continuation or a later reference. Only the former need separate storage.
func (c callBatch) validate(ctx context.Context, definition *definition, point run.RestorePoint) error {
	count, started := len(c.window), len(c.Invocations)
	limit := c.limit(definition)
	if started < limit || started > count {
		return ErrInvalidExecutionState
	}
	first := c.Invocations[0].reference
	active, outstanding := started, 0
	var continuations map[run.EffectPosition]bool
	for index, invocation := range c.Invocations {
		if err := ctx.Err(); err != nil {
			return err
		}
		id := invocation.reference
		if index < limit {
			if id.Step != first.Step || uint64(id.Index) != uint64(index) {
				return ErrInvalidExecutionState
			}
		} else if uint64(id.Index) >= uint64(limit) || c.Invocations[index-1].reference.Compare(id) >= 0 {
			return ErrInvalidExecutionState
		}
		if _, claimed := continuations[id]; claimed {
			return ErrInvalidExecutionState
		}
		call := c.window[index]
		var continued run.EffectPosition
		var pending bool
		switch progress := invocation.progress.(type) {
		case nil:
			outstanding++
		case *toolCallResult:
			active--
			if err := definition.validateCallResult(call.Name, *progress, ""); err != nil {
				return fmt.Errorf("%w: call result: %w", ErrInvalidExecutionState, err)
			}
		case runningDelegate:
			if call.child == nil {
				return ErrInvalidExecutionState
			}
		case resumedCall:
			if call.child != nil {
				return ErrInvalidExecutionState
			}
			continued, pending = progress.position, true
			outstanding++
		case *inputWait:
			if call.child != nil || !progress.Request.Valid() {
				return ErrInvalidExecutionState
			}
			continued = progress.Continuation
		}
		if continued.Valid() {
			if _, claimed := continuations[continued]; claimed || continued.Step <= id.Step || uint64(continued.Index) >= uint64(limit) {
				return ErrInvalidExecutionState
			}
			if continuations == nil {
				continuations = make(map[run.EffectPosition]bool)
			}
			continuations[continued] = pending
		}
	}
	if active == 0 || active > limit || started < count && active < limit {
		return ErrInvalidExecutionState
	}
	// The kernel supplies each pending or delivered-but-unconsumed Effect
	// exactly once. Match by position, independently of delivery order.
	for id := range point.Effects {
		position := id.Position()
		if !continuations[position] {
			index, found := c.declared(position)
			if !found || c.Invocations[index].progress != nil {
				return ErrInvalidExecutionState
			}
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

func (c callBatch) complete(completion run.Completion, d *definition) (*run.Failure, error) {
	index, found := c.pending(completion.Effect.Position())
	if !found {
		return nil, ErrInvalidProtocol
	}
	call := c.window[index]
	invocation := &c.Invocations[index]
	if call.child != nil {
		return nil, invocation.acceptDelegate(completion, call.child.Key)
	}
	return invocation.acceptToolSettlement(*call.ToolCall, completion, d)
}

func (c callBatch) exit(parent run.ProcessID, exit run.Exit) error {
	if owner, _ := exit.Child.Parent(); owner != parent {
		return ErrInvalidProtocol
	}
	key, _ := exit.Child.Key()
	for index, invocation := range c.Invocations {
		if _, running := invocation.progress.(runningDelegate); !running || c.window[index].child.Key != key {
			continue
		}
		result, err := delegateCallResult(exit.Termination)
		if err != nil {
			return err
		}
		c.Invocations[index].progress = &result
		return nil
	}
	return ErrInvalidProtocol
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
