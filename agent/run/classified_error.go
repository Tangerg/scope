package run

import (
	"context"
	"errors"
)

// ClassifiedError is a sentinel error that classifies the Failure of a process
// whose Step returns an error that wraps it.
type ClassifiedError struct {
	failure Failure
}

// NewClassifiedError panics if kind or code is invalid.
func NewClassifiedError(kind FailureKind, code, message string) *ClassifiedError {
	return &ClassifiedError{failure: NewFailureClassification(kind, code).Failure(message)}
}

func (c *ClassifiedError) Error() string { return c.failure.Message() }

func (c *ClassifiedError) Classification() FailureClassification {
	return c.failure.Classification()
}

// StepFailure returns the Failure of a process whose Step returns err. It
// returns false if err wraps no ClassifiedError, and for a cancellation or a
// contained panic.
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

func failureOf(err error, fallback FailureClassification) Failure {
	if failure, classified := StepFailure(err); classified {
		return failure
	}
	return fallback.causedBy(err)
}
