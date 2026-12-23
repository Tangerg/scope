package workflow

import (
	"errors"

	"github.com/Tangerg/scope/agent/internal/strategy/child"
	"github.com/Tangerg/scope/agent/run"
)

// AttemptResult is what an Attempt outputs: the value its child was given and
// how that went, because whatever follows a failure acts on the same value
// again. At most one of Termination and Rejection is set, the latter for a child
// that never started. Neither is set for a child not attempted yet, which lets a
// Loop start from one.
type AttemptResult[I any] struct {
	Input       I               `json:"input"`
	Termination run.Termination `json:"termination,omitzero"`
	Rejection   run.Failure     `json:"rejection,omitzero"`
}

// Output decodes what a completed child returned. The error of any other child
// keeps the classification a [Call] of it would fail the Workflow with, so a
// callback that returns the error fails the Workflow in the same way.
func (a AttemptResult[I]) Output[O any]() (O, error) {
	var zero O
	var answer child.Invocation
	switch {
	case a.Termination.Valid():
		answer = child.Exited(a.Termination)
	case a.Rejection.Valid():
		answer = child.Rejected(a.Rejection)
	default:
		return zero, errors.New("workflow: no child was attempted")
	}
	output, failure := answer.Outcome(failureChildNotCompleted, "attempted child")
	if failure.Valid() {
		return zero, failure.Err()
	}
	return output.Decode[O]()
}
