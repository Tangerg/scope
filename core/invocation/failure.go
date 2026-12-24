package invocation

import (
	"errors"
	"fmt"

	"github.com/samber/lo"

	"github.com/Tangerg/scope/core/internal/errscope"
)

var ErrInvalidFailure = errors.New("invocation: invalid call failure")

type FailureKind string

// FailureNone classifies a nil error and is never the Kind of a [Failure].
// FailureFailed proves that the call did not succeed, not that it had no effect
// or used no tokens. FailureNotExecuted proves that the provider did no work.
const (
	FailureNone        FailureKind = ""
	FailureUnknown     FailureKind = "unknown"
	FailureFailed      FailureKind = "failed"
	FailureNotExecuted FailureKind = "not_executed"
)

func (f FailureKind) Valid() bool {
	return f == FailureUnknown || f == FailureFailed || f == FailureNotExecuted
}

// Failure states the outcome of one complete call or stream. A Failure inside
// Cause belongs to a nested call and does not change Kind, so a composition
// that already did work returns its own Failure.
type Failure struct {
	Kind  FailureKind
	Cause error
}

func (f *Failure) Error() string {
	if f == nil || !f.Kind.Valid() || lo.IsNil(f.Cause) {
		return ErrInvalidFailure.Error()
	}
	return fmt.Sprintf("invocation: %s: %v", f.Kind, f.Cause)
}

func (f *Failure) Unwrap() error {
	if f == nil || lo.IsNil(f.Cause) {
		return nil
	}
	return f.Cause
}

func (f *Failure) Validate() error {
	if f == nil || !f.Kind.Valid() || lo.IsNil(f.Cause) {
		return ErrInvalidFailure
	}
	return nil
}

type exchangeError interface {
	error
	Sent() bool
	Answered() bool
}

// FailureOf returns err, which ended the exchange of a call with its provider,
// as a [Failure], and nil for nil. The outermost error in err with these methods
// decides the Kind:
//
//	Sent() bool     // whether the provider can have received a request
//	Answered() bool // whether the provider answered that the call failed
//
// Nothing sent is FailureNotExecuted, an answer is FailureFailed, and anything
// else, such as an error without the methods, is FailureUnknown.
func FailureOf(err error) error {
	if err == nil {
		return nil
	}
	kind := FailureUnknown
	if exchange, found := errscope.Find[exchangeError](err); found {
		switch {
		case !exchange.Sent():
			kind = FailureNotExecuted
		case exchange.Answered():
			kind = FailureFailed
		}
	}
	return &Failure{Kind: kind, Cause: err}
}

// ClassifyFailure returns the Kind of the one [Failure] that err wraps. An
// error without a valid Failure, or one that joins several errors, is
// FailureUnknown.
func ClassifyFailure(err error) FailureKind {
	if err == nil {
		return FailureNone
	}
	failure, found := errscope.Find[*Failure](err)
	if !found || failure.Validate() != nil {
		return FailureUnknown
	}
	return failure.Kind
}

// Evidence is what a composition knows of its call when an error ends it. A
// prerequisite is a step without which the call itself is never made.
type Evidence uint8

const (
	NoEvidence Evidence = iota
	PrerequisiteFailed
	PrerequisiteCompleted
	OutputObserved
)

// Reconcile returns err as the outcome of the whole call. It wraps err in a
// [Failure] where the evidence changes the Kind:
//
//   - After a failed prerequisite, an unknown outcome is FailureFailed.
//   - After a completed prerequisite, non-execution is FailureFailed.
//   - After an output, non-execution is FailureUnknown.
func (e Evidence) Reconcile(err error) error {
	switch kind := ClassifyFailure(err); {
	case e == PrerequisiteFailed && kind == FailureUnknown, e == PrerequisiteCompleted && kind == FailureNotExecuted:
		return &Failure{Kind: FailureFailed, Cause: err}
	case e == OutputObserved && kind == FailureNotExecuted:
		return &Failure{Kind: FailureUnknown, Cause: fmt.Errorf("observed work contradicts non-execution: %w", err)}
	default:
		return err
	}
}
