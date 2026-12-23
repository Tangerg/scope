package eval

import (
	"context"
	"fmt"
)

const DefaultMaxConcurrency = 4

// ErrorPolicy decides whether an error stops a [Suite] or an [Experiment]. The
// zero value selects [ErrorCollect], which records the error and continues.
type ErrorPolicy string

const (
	ErrorCollect  ErrorPolicy = "collect"
	ErrorFailFast ErrorPolicy = "fail_fast"
)

func (e ErrorPolicy) normalize() (ErrorPolicy, error) {
	if e == "" {
		return ErrorCollect, nil
	}
	switch e {
	case ErrorCollect, ErrorFailFast:
		return e, nil
	default:
		return "", fmt.Errorf("eval: unsupported error policy %q", e)
	}
}

// ExperimentConfig configures an [Experiment]. MaxConcurrency limits the cases
// that run at once, each with as many assessments as its suite allows. Zero
// selects [DefaultMaxConcurrency].
type ExperimentConfig[T any] struct {
	Dataset        Dataset[T]
	Suite          *Suite[T]
	MaxConcurrency int
	ErrorPolicy    ErrorPolicy
}

// Experiment runs a [Suite] on every case of a [Dataset].
type Experiment[T any] struct {
	dataset        Dataset[T]
	suite          *Suite[T]
	maxConcurrency int
	errorPolicy    ErrorPolicy
}

func NewExperiment[T any](config ExperimentConfig[T]) (Experiment[T], error) {
	if config.Dataset.fixtureID == "" {
		return Experiment[T]{}, fmt.Errorf("%w: dataset fixture identity is required", ErrInvalidExperiment)
	}
	if config.Suite == nil || len(config.Suite.assessments) == 0 {
		return Experiment[T]{}, fmt.Errorf("%w: suite is uninitialized", ErrInvalidExperiment)
	}
	concurrency, err := maxConcurrency(config.MaxConcurrency, DefaultMaxConcurrency)
	if err != nil {
		return Experiment[T]{}, fmt.Errorf("%w: %w", ErrInvalidExperiment, err)
	}
	policy, err := config.ErrorPolicy.normalize()
	if err != nil {
		return Experiment[T]{}, fmt.Errorf("%w: %w", ErrInvalidExperiment, err)
	}
	return Experiment[T]{
		dataset: config.Dataset, suite: config.Suite,
		maxConcurrency: concurrency, errorPolicy: policy,
	}, nil
}

// Run returns a report on every case, even with an error. An assessment that
// did not run has [ErrNotEvaluated].
func (e Experiment[T]) Run(ctx context.Context) (ExperimentReport, error) {
	if e.suite == nil || e.dataset.fixtureID == "" {
		return ExperimentReport{}, fmt.Errorf("%w: uninitialized experiment", ErrInvalidExperiment)
	}
	results := make([]CaseResult, len(e.dataset.cases))
	runErr := e.execute(ctx, results)
	cause := ctx.Err()
	for index, caseValue := range e.dataset.cases {
		result := &results[index]
		result.ID, result.Metadata = caseValue.ID, caseValue.Metadata
		if len(result.Result.Results) == 0 {
			result.Result = e.suite.unevaluated(cause)
		}
	}
	report, err := NewExperimentReport(e.dataset.fixtureID, results)
	if runErr != nil {
		return report, runErr
	}
	if ctxErr := ctx.Err(); ctxErr != nil {
		return report, ctxErr
	}
	return report, err
}

func (e Experiment[T]) execute(ctx context.Context, results []CaseResult) error {
	return runBounded(ctx, len(results), e.maxConcurrency, func(ctx context.Context, index int) error {
		caseValue := e.dataset.cases[index]
		result, err := e.suite.Run(ctx, caseValue.Subject)
		results[index].Result = result
		if e.errorPolicy == ErrorCollect {
			return nil
		}
		if err == nil {
			err = result.Err()
		}
		if err != nil {
			return fmt.Errorf("eval: case %q: %w", caseValue.ID, err)
		}
		return nil
	})
}
