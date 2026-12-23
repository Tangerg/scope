package workflow

import (
	"errors"

	"github.com/Tangerg/scope/agent/internal/strategy/child"
	"github.com/Tangerg/scope/agent/run"
)

// AttemptResult is the output of an [Attempt]: the value its child was given
// and how that ended. Rejection is set if the child did not start, and
// Termination otherwise. Neither is set in the value with which a [Loop] of
// Attempts starts.
type AttemptResult[I any] struct {
	Input       I               `json:"input"`
	Termination run.Termination `json:"termination,omitzero"`
	Rejection   run.Failure     `json:"rejection,omitzero"`
}

// Output decodes the output of a completed child. For any other child, it
// returns the error with which a [Call] of the child would fail the Workflow.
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
