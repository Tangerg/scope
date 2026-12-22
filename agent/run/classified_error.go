package run

import (
	"context"
	"errors"
)

// ClassifiedError is a sentinel that owns the Failure kind and code persisted
// when an error wrapping it leaves Execution.Step, so no separate mapping can
// disagree with the declaration.
type ClassifiedError struct {
	failure Failure
}

// NewClassifiedError declares one sentinel together with the Failure the Runtime
// persists when Execution.Step returns an error wrapping it; the persisted
// message is the complete wrapped diagnostic. An invalid kind or code is a
// programming error and panics.
func NewClassifiedError(kind FailureKind, code, message string) *ClassifiedError {
	return &ClassifiedError{failure: NewFailureClassification(kind, code).Failure(message)}
}

func (c *ClassifiedError) Error() string { return c.failure.Message() }

// Classification is what a Host compares with Failure.Classification to
// recognize this sentinel in a recorded Failure.
func (c *ClassifiedError) Classification() FailureClassification {
	return c.failure.Classification()
}

// StepFailure reports the Failure the Runtime persists when Execution.Step
// returns an error wrapping a ClassifiedError. Its message includes the complete
// wrapped diagnostic. It reports false for an error the Runtime records as
// execution.step.failed, and for cancellation and contained panics, whose
// classifications the Runtime owns.
func StepFailure(err error) (Failure, bool) {
	if sealed, ok := errors.AsType[*callbackError](err); ok {
		return sealed.step, sealed.step.Valid()
	}
	if err == nil || errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
		return Failure{}, false
	}
	if _, contained := errors.AsType[*CallbackPanicError](err); contained {
		return Failure{}, false
	}
	classified, ok := errors.AsType[*ClassifiedError](err)
	if !ok {
		return Failure{}, false
	}
	return classified.Classification().causedBy(err), true
}

// failureOf records err as it classifies itself, or else under fallback.
func failureOf(err error, fallback FailureClassification) Failure {
	if failure, classified := StepFailure(err); classified {
		return failure
	}
	return fallback.causedBy(err)
}
