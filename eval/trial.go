package eval

import (
	"context"
	"errors"
	"fmt"

	"github.com/samber/lo"
)

var ErrInvalidTrial = errors.New("eval: invalid trial")

// TrialSample is a case with the execution of the target on it.
type TrialSample[I, O any] struct {
	Case      Case[I]
	Execution Execution[O]
}

// TrialConfig configures a [Trial]. Both fields are required.
type TrialConfig[I, O any] struct {
	Target Target[I, O]
	Suite  *Suite[TrialSample[I, O]]
}

// Trial runs a [Target] on a case and assesses the execution. It is safe for
// concurrent use if its target is.
type Trial[I, O any] struct {
	target Target[I, O]
	suite  *Suite[TrialSample[I, O]]
}

func NewTrial[I, O any](config TrialConfig[I, O]) (*Trial[I, O], error) {
	if lo.IsNil(config.Target) {
		return nil, fmt.Errorf("%w: target is nil", ErrInvalidTrial)
	}
	if config.Suite == nil || len(config.Suite.assessments) == 0 {
		return nil, fmt.Errorf("%w: suite is uninitialized", ErrInvalidTrial)
	}
	return &Trial[I, O]{target: config.Target, suite: config.Suite}, nil
}

// Run returns what it has even with an error. If there is no execution, every
// assessment has [ErrNotEvaluated]. An execution without output is still
// assessed.
func (t *Trial[I, O]) Run(ctx context.Context, caseValue Case[I]) (TrialResult[O], error) {
	if t == nil || lo.IsNil(t.target) || t.suite == nil {
		return TrialResult[O]{}, fmt.Errorf("%w: uninitialized trial", ErrInvalidTrial)
	}
	if err := caseValue.ID.Validate(); err != nil {
		return TrialResult[O]{}, err
	}
	result := TrialResult[O]{Case: CaseResult{
		ID: caseValue.ID, Metadata: caseValue.Metadata.Clone(),
	}}
	if err := ctx.Err(); err != nil {
		result.ExecutionError = err
		result.Case.Result = t.suite.unevaluated(err)
		return result, err
	}
	execution, err := t.target.Run(ctx, caseValue.Subject)
	if err == nil {
		err = execution.Validate()
	}
	if err != nil {
		result.Case.Result = t.suite.unevaluated(nil)
		result.ExecutionError = err
		return result, err
	}
	execution = execution.snapshot()
	result.Execution = &execution
	result.Case.Result, err = t.suite.Run(ctx, TrialSample[I, O]{Case: caseValue.clone(), Execution: execution})
	return result, err
}

// TrialResult holds the execution of a target and its assessment.
// ExecutionError is set if there is no Execution. [NewExperimentReport] takes
// the Case together with others.
type TrialResult[O any] struct {
	Case           CaseResult
	Execution      *Execution[O]
	ExecutionError error
}
