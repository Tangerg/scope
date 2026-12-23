package tool

import (
	"errors"
	"fmt"
	"slices"

	"github.com/samber/lo"

	"github.com/Tangerg/scope/core/internal/errscope"
)

var ErrInvalidFailure = errors.New("tool: invalid failure")

type FailureKind string

const (
	// FailureKindFailed means the call did not succeed. It may still have had
	// effects.
	FailureKindFailed FailureKind = "failed"
	// FailureKindRejected means the call was not permitted to run.
	FailureKindRejected FailureKind = "rejected"
)

func (FailureKind) JSONSchemaEnum() []string {
	return []string{string(FailureKindRejected), string(FailureKindFailed)}
}

type FailureConfig struct {
	Kind   FailureKind
	Output Output
	Cause  error
}

// Failure is the definite unsuccessful outcome of a call. The model sees its
// output. Its cause is for diagnostics, and neither errors.Is nor errors.As
// finds it.
type Failure struct {
	kind   FailureKind
	cause  error
	output Output
}

// NewFailure copies the output. A Failure wrapped with %w keeps its meaning.
func NewFailure(config FailureConfig) (*Failure, error) {
	if !slices.Contains(config.Kind.JSONSchemaEnum(), string(config.Kind)) {
		return nil, fmt.Errorf("%w: kind %q", ErrInvalidFailure, config.Kind)
	}
	if config.Cause != nil && lo.IsNil(config.Cause) {
		return nil, fmt.Errorf("%w: cause is typed nil", ErrInvalidFailure)
	}
	output := config.Output.Clone()
	if err := output.Validate(); err != nil {
		return nil, fmt.Errorf("%w: output: %w", ErrInvalidFailure, err)
	}
	return &Failure{kind: config.Kind, cause: config.Cause, output: output}, nil
}

// FailureFromCause returns a Failure whose output is the text of cause. When
// that text is not a valid output, it returns an ordinary error instead.
func FailureFromCause(kind FailureKind, cause error) error {
	if lo.IsNil(cause) {
		return fmt.Errorf("%w: cause must be non-nil", ErrInvalidFailure)
	}
	failure, err := NewFailure(FailureConfig{Kind: kind, Output: NewTextOutput(cause.Error()), Cause: cause})
	if err != nil {
		return errors.Join(cause, err)
	}
	return failure
}

func (f *Failure) Error() string {
	if f == nil || f.kind == "" {
		return ErrInvalidFailure.Error()
	}
	if lo.IsNil(f.cause) {
		return "tool: " + string(f.kind)
	}
	return f.cause.Error()
}

// Cause returns nil when the Failure has none.
func (f *Failure) Cause() error {
	if f == nil {
		return nil
	}
	return f.cause
}

func (f *Failure) Kind() FailureKind {
	if f == nil {
		return ""
	}
	return f.kind
}

func (f *Failure) Validate() error {
	if f == nil || f.kind == "" {
		return ErrInvalidFailure
	}
	return nil
}

// Output returns a copy.
func (f *Failure) Output() Output {
	if f == nil {
		return Output{}
	}
	return f.output.Clone()
}

// ClassifyFailure returns the Failure that err wraps. Unlike errors.As it does
// not look inside an error that joins several others; only the code that joined
// them knows their common outcome.
func ClassifyFailure(err error) (*Failure, bool) {
	failure, found := errscope.Find[*Failure](err)
	if !found || failure.Validate() != nil {
		return nil, false
	}
	return failure, true
}
