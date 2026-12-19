package planning

import (
	"context"
	"fmt"

	"github.com/Tangerg/scope/agent/internal/strategy/child"
	"github.com/Tangerg/scope/agent/run"
)

// executionState awaits at most one operation. Awaiting none, it has yet to
// request its initial observation; otherwise the awaited variant alone decides
// what the next Step accepts, so no separate phase can disagree with it.
type executionState struct {
	Input      run.Payload    `json:"input" jsonwire:"required"`
	WorldState WorldState     `json:"world_state" jsonwire:"required"`
	Attempts   []Attempt      `json:"attempts,omitempty"`
	Sense      *awaitedSense  `json:"sense,omitzero"`
	Action     *awaitedAction `json:"action,omitzero"`
}

// awaitedSense is an observation in flight. Confirms names the completed
// Action whose effects it checks; it is empty for the initial observation and
// after a failed attempt.
type awaitedSense struct {
	Effect   run.EffectID `json:"effect"`
	Confirms string       `json:"confirms,omitempty"`
}

// awaitedAction is an Action in flight. Its binding decides whether it runs as
// a dispatcher Effect or as a child Process, and exactly that one is recorded.
type awaitedAction struct {
	Name   string            `json:"name"`
	Effect run.EffectID      `json:"effect,omitzero"`
	Child  *child.Invocation `json:"child,omitzero"`
}

func (e executionState) restore(ctx context.Context, definition *definition, excluded excludedActions) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if err := definition.descriptor.ValidateInput(e.Input); err != nil {
		return fmt.Errorf("%w: input schema: %w", ErrInvalidExecutionState, err)
	}
	if !definition.maxActionAttempts.Allows(uint64(len(e.Attempts))) {
		return fmt.Errorf("%w: action attempt count exceeds configured limit", ErrInvalidExecutionState)
	}
	for index, attempt := range e.Attempts {
		if err := ctx.Err(); err != nil {
			return err
		}
		if err := attempt.Validate(); err != nil {
			return fmt.Errorf("%w: attempt %d: %w", ErrInvalidExecutionState, index, err)
		}
		name := string(attempt.ActionName)
		if _, found := definition.binding(name); !found {
			return fmt.Errorf("%w: attempt references unknown Action %q", ErrInvalidExecutionState, name)
		}
		if excluded[name] {
			return fmt.Errorf("%w: Action %q was attempted after exclusion", ErrInvalidExecutionState, name)
		}
		excluded.record(attempt)
	}
	if e.Sense != nil && e.Action != nil {
		return fmt.Errorf("%w: an observation and an Action are awaited at once", ErrInvalidExecutionState)
	}
	switch {
	case e.Sense != nil:
		if !singleEffect(e.Sense.Effect) {
			return fmt.Errorf("%w: observation Effect is invalid", ErrInvalidExecutionState)
		}
		if e.Sense.Confirms != "" {
			_, err := e.pendingAction(definition, excluded, e.Sense.Confirms)
			return err
		}
	case e.Action != nil:
		binding, err := e.pendingAction(definition, excluded, e.Action.Name)
		if err != nil {
			return err
		}
		return e.Action.validate(binding, uint64(len(e.Attempts))+1)
	case len(e.Attempts) != 0:
		return fmt.Errorf("%w: only the initial observation awaits nothing", ErrInvalidExecutionState)
	}
	return nil
}

// Planning declares one Effect per Step, including the observation that
// follows an Action. Consuming earlier messages does not change its index.
func singleEffect(effect run.EffectID) bool {
	return effect.Valid() && effect.Index == 0
}

func (a awaitedAction) validate(binding actionDeclaration, attempt uint64) error {
	if !binding.delegatesToChild() {
		if !singleEffect(a.Effect) || a.Child != nil {
			return fmt.Errorf("%w: dispatcher Action requires exactly its Effect", ErrInvalidExecutionState)
		}
		return nil
	}
	if a.Effect.Valid() || a.Child == nil {
		return fmt.Errorf("%w: child Action requires exactly its running child", ErrInvalidExecutionState)
	}
	if err := a.Child.ValidateSingle(func() (run.ChildKey, error) { return planningChildKey(a.Name, attempt) }); err != nil {
		return fmt.Errorf("%w: child: %w", ErrInvalidExecutionState, err)
	}
	return nil
}

// The last observation and completed attempts are the evidence that admitted
// a pending Action. They stay unchanged until its confirmation arrives.
func (e executionState) pendingAction(definition *definition, excluded excludedActions, name string) (actionDeclaration, error) {
	if _, stop := e.beforePlanning(definition); stop {
		return actionDeclaration{}, fmt.Errorf("%w: no further Action was admissible", ErrInvalidExecutionState)
	}
	binding, found := definition.binding(name)
	if !found {
		return actionDeclaration{}, fmt.Errorf("%w: unknown current Action %q", ErrInvalidExecutionState, name)
	}
	if excluded[name] || !binding.action.Applicable(e.WorldState) {
		return actionDeclaration{}, fmt.Errorf("%w: current Action %q was excluded or inapplicable", ErrInvalidExecutionState, name)
	}
	return binding, nil
}

func (e executionState) beforePlanning(definition *definition) (Outcome, bool) {
	if definition.goal.SatisfiedBy(e.WorldState) {
		return OutcomeAchieved, true
	}
	if !definition.maxActionAttempts.Allows(uint64(len(e.Attempts)), 1) {
		return OutcomeExhausted, true
	}
	return OutcomeInvalid, false
}

func (e executionState) snapshot() (run.ExecutionState, error) {
	return run.EncodeExecutionState(executionStateKind, e)
}
