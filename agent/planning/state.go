package planning

import (
	"strconv"

	"github.com/Tangerg/scope/agent/internal/strategy/child"
	"github.com/Tangerg/scope/agent/run"
)

type executionState struct {
	WorldState WorldState       `json:"world_state" jsonwire:"required"`
	Attempts   []Attempt        `json:"attempts,omitempty"`
	Action     string           `json:"action,omitempty"`
	Sensing    bool             `json:"sensing,omitzero"`
	Child      child.Invocation `json:"child" jsonwire:"required"`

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

func (e *executionState) restore(process run.ProcessID) error {
	for _, attempt := range e.Attempts {
		e.indexAttempt(attempt)
	}
	key, err := e.childKey()
	if err != nil {
		return err
	}
	return e.Child.Bind(process, key)
}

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
