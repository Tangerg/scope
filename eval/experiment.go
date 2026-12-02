package eval

import (
	"cmp"
	"context"
	"errors"
	"fmt"

	"golang.org/x/sync/errgroup"
)

const DefaultMaxConcurrency = 4

// maxConcurrency is the one concurrency rule of composites, Suites and
// Experiments: zero selects the owner's default and a negative limit is invalid.
func maxConcurrency(configured, fallback int) (int, error) {
	if configured < 0 {
		return 0, errors.New("maximum concurrency must not be negative")
	}
	return cmp.Or(configured, fallback), nil
}

// ErrorPolicy controls whether independent failures are collected or stop new
// scheduling at the Suite or Experiment boundary that owns the policy.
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

// ExperimentConfig binds fixed case inputs and context to a Suite. MaxConcurrency
// limits concurrent cases; zero selects DefaultMaxConcurrency. A Suite defaults
// to one assessment at a time. Explicitly increasing both limits multiplies the
// maximum number of direct assessment calls.
type ExperimentConfig[T any] struct {
	Dataset        Dataset[T]
	Suite          *Suite[T]
	MaxConcurrency int
	ErrorPolicy    ErrorPolicy
}

// Experiment is an immutable plan for evaluating one Dataset. It owns bounded
// scheduling and error semantics, but no persistence, artifacts, or product
// identity.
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
	group, groupContext := errgroup.WithContext(ctx)
	group.SetLimit(min(e.maxConcurrency, len(results)))
	for index, caseValue := range e.dataset.cases {
		if groupContext.Err() != nil {
			break
		}
		group.Go(func() error {
			if groupContext.Err() != nil {
				return nil
			}
			result, err := e.suite.Run(groupContext, caseValue.Subject)
			results[index].Result = result
			if e.errorPolicy == ErrorFailFast {
				if err == nil {
					err = result.Err()
				}
				if err != nil {
					return fmt.Errorf("eval: case %q: %w", caseValue.ID, err)
				}
			}
			return nil
		})
	}
	return group.Wait()
}
