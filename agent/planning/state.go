package planning

import (
	"context"
	"fmt"
	"strconv"

	"github.com/Tangerg/scope/agent/internal/strategy/child"
	"github.com/Tangerg/scope/agent/run"
)

// executionState awaits exactly one child once a Step has requested the
// initial observation. Observations and Actions alternate, so the pair of
// Action and Sensing alone says what the child does and what follows it.
type executionState struct {
	WorldState WorldState `json:"world_state" jsonwire:"required"`
	Attempts   []Attempt  `json:"attempts,omitempty"`
	// Action names the Action the child performs or, while Sensing, the
	// completed Action whose effects the observation confirms. It is empty for
	// the initial observation and for the one after a failed attempt.
	Action  string           `json:"action,omitempty"`
	Sensing bool             `json:"sensing,omitzero"`
	Child   child.Invocation `json:"child" jsonwire:"required"`

	// Attempts own the history. Only failed or unconfirmed attempts
	// contribute to this index, rebuilt in order when restoring.
	excluded map[string]bool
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

// childKey numbers Actions by attempt and observations by the attempts they
// follow. An observation that confirms an Action follows the attempt it is
// about to record.
func (e *executionState) childKey() (run.ChildKey, error) {
	ordinal := uint64(len(e.Attempts))
	if e.Action != "" {
		ordinal++
	}
	if e.Sensing {
		return run.DeriveChildKey("planning.sense", strconv.FormatUint(ordinal, 10))
	}
	return run.DeriveChildKey("planning.action", e.Action, strconv.FormatUint(ordinal, 10))
}

func (e *executionState) restore(ctx context.Context, definition *definition, point run.RestorePoint) error {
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
		if _, found := definition.action(name); !found {
			return fmt.Errorf("%w: attempt references unknown Action %q", ErrInvalidExecutionState, name)
		}
		if e.excluded[name] {
			return fmt.Errorf("%w: Action %q was attempted after exclusion", ErrInvalidExecutionState, name)
		}
		e.indexAttempt(attempt)
	}
	if e.Action != "" || !e.Sensing {
		if err := e.validateAction(definition); err != nil {
			return err
		}
	}
	key, err := e.childKey()
	if err != nil {
		return fmt.Errorf("%w: child key: %w", ErrInvalidExecutionState, err)
	}
	if err := e.Child.Restore(point, key); err != nil {
		return fmt.Errorf("%w: child: %w", ErrInvalidExecutionState, err)
	}
	return nil
}

// validateAction holds the current Action to the evidence that selected it: the
// last observation and the attempts before it, which stay unchanged until its
// confirmation arrives.
func (e *executionState) validateAction(definition *definition) error {
	if _, settled := e.settled(definition); settled {
		return fmt.Errorf("%w: no further Action was admissible", ErrInvalidExecutionState)
	}
	binding, found := definition.action(e.Action)
	if !found {
		return fmt.Errorf("%w: unknown current Action %q", ErrInvalidExecutionState, e.Action)
	}
	if e.excluded[e.Action] || !binding.Action.Applicable(e.WorldState) {
		return fmt.Errorf("%w: current Action %q was excluded or inapplicable", ErrInvalidExecutionState, e.Action)
	}
	return nil
}

// settled reports the Outcome that needs no further planning pass.
func (e *executionState) settled(definition *definition) (Outcome, bool) {
	if definition.goal.SatisfiedBy(e.WorldState) {
		return OutcomeAchieved, true
	}
	if !definition.maxActionAttempts.Allows(uint64(len(e.Attempts)), 1) {
		return OutcomeExhausted, true
	}
	return OutcomeInvalid, false
}

func (e *executionState) snapshot() (run.ExecutionState, error) {
	return run.NewExecutionState(executionStateKind, e)
}
