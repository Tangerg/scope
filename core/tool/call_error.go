package tool

import (
	"errors"
	"fmt"

	"github.com/samber/lo"

	"github.com/Tangerg/scope/core/internal/errscope"
)

var ErrInvalidCallError = errors.New("tool: invalid call error")

// CallErrorConfig attaches to Cause what was observed before it, such as
// effects that were acknowledged.
type CallErrorConfig struct {
	Cause    error
	Evidence Output
}

// CallError carries evidence observed before an error whose outcome stays
// unknown. It unwraps to the original error. The evidence is for diagnostics:
// it is not a result for the model, and it does not show whether a retry is
// safe.
type CallError struct {
	cause    error
	evidence Output
}

func NewCallError(config CallErrorConfig) (*CallError, error) {
	if lo.IsNil(config.Cause) {
		return nil, fmt.Errorf("%w: cause is required", ErrInvalidCallError)
	}
	evidence := config.Evidence.Clone()
	if err := evidence.Validate(); err != nil {
		return nil, fmt.Errorf("%w: evidence: %w", ErrInvalidCallError, err)
	}
	return &CallError{cause: config.Cause, evidence: evidence}, nil
}

func (c *CallError) Error() string {
	if c == nil || lo.IsNil(c.cause) {
		return ErrInvalidCallError.Error()
	}
	return c.cause.Error()
}

func (c *CallError) Unwrap() error {
	if c == nil {
		return nil
	}
	return c.cause
}

func (c *CallError) Validate() error {
	if c == nil || c.cause == nil {
		return fmt.Errorf("%w: cause is required", ErrInvalidCallError)
	}
	return nil
}

// Evidence returns a copy. Empty evidence does not prove that nothing happened.
func (c *CallError) Evidence() Output {
	if c == nil {
		return Output{}
	}
	return c.evidence.Clone()
}

// ClassifyCallError returns the CallError that err wraps. It does not look
// inside an error that joins several others.
func ClassifyCallError(err error) (*CallError, bool) {
	observation, found := errscope.Find[*CallError](err)
	if !found || observation.Validate() != nil {
		return nil, false
	}
	return observation, true
}

// IsCallCause reports whether err wraps target. Unlike errors.Is it does not
// look inside an error that joins several others, because one failed operation
// does not settle a batch.
func IsCallCause(err, target error) bool {
	return errscope.Is(err, target)
}
