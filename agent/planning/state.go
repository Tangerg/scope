package planning

import (
	"context"
	"fmt"

	"github.com/Tangerg/scope/agent/internal/strategy/awaited"
	"github.com/Tangerg/scope/agent/internal/strategy/child"
	"github.com/Tangerg/scope/agent/run"
)

// executionState awaits at most one operation. Awaiting none, it has yet to
// request its initial observation; otherwise the awaited variant alone decides
// what the next Step accepts, so no separate phase can disagree with it.
type executionState struct {
	Input      run.Payload    `json:"input"`
	WorldState WorldState     `json:"world_state" jsonwire:"required"`
	Attempts   []Attempt      `json:"attempts,omitempty"`
	Sense      *awaitedSense  `json:"sense,omitzero"`
	Action     *awaitedAction `json:"action,omitzero"`

	// Attempts own the history. Only failed or unconfirmed attempts
	// contribute to this index, rebuilt in order when restoring.
	excluded map[string]bool
}

// awaitedSense is an observation in flight. Confirms names the completed
// Action whose effects it checks; it is empty for the initial observation and
// after a failed attempt.
type awaitedSense struct {
	effect   run.EffectID
	Confirms string `json:"confirms,omitempty"`
}

// awaitedAction is an Action in flight. Its binding decides whether it runs as
// a dispatcher Effect or as a child Process. Only the child has its own state.
type awaitedAction struct {
	effect run.EffectID
	Name   string            `json:"name"`
	Child  *child.Invocation `json:"child,omitzero"`
}

func (e *executionState) recordAttempt(attempt Attempt) {
	e.Attempts = append(e.Attempts, attempt)
	e.indexAttempt(attempt)
}

func (e *executionState) indexAttempt(attempt Attempt) {
	if attempt.Status == AttemptSucceeded {
		return
	}
	if e.excluded == nil {
		e.excluded = make(map[string]bool)
	}
	e.excluded[string(attempt.ActionName)] = true
}

func (e *executionState) restore(ctx context.Context, definition *definition, point run.RestorePoint) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	input, checkErr := definition.descriptor.AdmitInput(e.Input)
	if checkErr != nil {
		return fmt.Errorf("%w: input schema: %w", ErrInvalidExecutionState, checkErr)
	}
	e.Input = input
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
		if e.excluded[name] {
			return fmt.Errorf("%w: Action %q was attempted after exclusion", ErrInvalidExecutionState, name)
		}
		e.indexAttempt(attempt)
	}
	if e.Sense != nil && e.Action != nil {
		return fmt.Errorf("%w: an observation and an Action are awaited at once", ErrInvalidExecutionState)
	}
	switch {
	case e.Sense != nil:
		if e.Sense.Confirms != "" {
			if _, err := e.pendingAction(definition, e.Sense.Confirms); err != nil {
				return err
			}
		}
		id, err := awaited.Single(point, ErrInvalidExecutionState)
		e.Sense.effect = id
		return err
	case e.Action != nil:
		binding, err := e.pendingAction(definition, e.Action.Name)
		if err != nil {
			return err
		}
		return e.Action.restore(binding, uint64(len(e.Attempts))+1, point)
	case len(e.Attempts) != 0:
		return fmt.Errorf("%w: only the initial observation awaits nothing", ErrInvalidExecutionState)
	}
	return awaited.None(point, ErrInvalidExecutionState)
}

func (a *awaitedAction) restore(binding actionDeclaration, attempt uint64, point run.RestorePoint) error {
	if !binding.delegatesToChild() {
		if a.Child != nil {
			return fmt.Errorf("%w: dispatcher Action requires exactly its Effect", ErrInvalidExecutionState)
		}
		id, err := awaited.Single(point, ErrInvalidExecutionState)
		a.effect = id
		return err
	}
	if a.Child == nil {
		return fmt.Errorf("%w: child Action requires exactly its running child", ErrInvalidExecutionState)
	}
	key, err := planningChildKey(a.Name, attempt)
	if err != nil {
		return fmt.Errorf("%w: child key: %w", ErrInvalidExecutionState, err)
	}
	if err = a.Child.RestoreSingle(point, key); err != nil {
		return fmt.Errorf("%w: child: %w", ErrInvalidExecutionState, err)
	}
	return nil
}

// The last observation and completed attempts are the evidence that admitted
// a pending Action. They stay unchanged until its confirmation arrives.
func (e executionState) pendingAction(definition *definition, name string) (actionDeclaration, error) {
	if _, stop := e.beforePlanning(definition); stop {
		return actionDeclaration{}, fmt.Errorf("%w: no further Action was admissible", ErrInvalidExecutionState)
	}
	binding, found := definition.binding(name)
	if !found {
		return actionDeclaration{}, fmt.Errorf("%w: unknown current Action %q", ErrInvalidExecutionState, name)
	}
	if e.excluded[name] || !binding.action.Applicable(e.WorldState) {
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
	return run.NewExecutionState(executionStateKind, e)
}
