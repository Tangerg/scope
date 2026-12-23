package eval

import (
	"context"
	"errors"
	"fmt"
	"slices"
)

const DefaultSuiteConcurrency = 1

// SuiteConfig configures a [Suite]. MaxConcurrency limits the assessments that
// run at once. Zero selects [DefaultSuiteConcurrency].
type SuiteConfig[T any] struct {
	Assessments    []Assessment[T]
	MaxConcurrency int
	ErrorPolicy    ErrorPolicy
}

// Suite runs several assessments on one subject.
type Suite[T any] struct {
	assessments    []Assessment[T]
	maxConcurrency int
	errorPolicy    ErrorPolicy
}

func NewSuite[T any](config SuiteConfig[T]) (*Suite[T], error) {
	if len(config.Assessments) == 0 {
		return nil, fmt.Errorf("%w: at least one assessment is required", ErrInvalidEvaluatorConfig)
	}
	seen := make(map[AssessmentID]struct{}, len(config.Assessments))
	for _, assessment := range config.Assessments {
		if !assessment.Valid() {
			return nil, fmt.Errorf("%w: %w: assessment was not constructed with NewAssessment", ErrInvalidEvaluatorConfig, ErrInvalidAssessment)
		}
		if _, exists := seen[assessment.ID()]; exists {
			return nil, fmt.Errorf("%w: duplicate assessment %q", ErrInvalidEvaluatorConfig, assessment.ID())
		}
		seen[assessment.ID()] = struct{}{}
	}
	policy, err := config.ErrorPolicy.normalize()
	if err != nil {
		return nil, fmt.Errorf("%w: %w", ErrInvalidEvaluatorConfig, err)
	}
	concurrency, err := maxConcurrency(config.MaxConcurrency, DefaultSuiteConcurrency)
	if err != nil {
		return nil, fmt.Errorf("%w: %w", ErrInvalidEvaluatorConfig, err)
	}
	return &Suite[T]{
		assessments:    slices.Clone(config.Assessments),
		maxConcurrency: concurrency, errorPolicy: policy,
	}, nil
}

// Run returns a result for every assessment, even with an error. An assessment
// that did not run has [ErrNotEvaluated]. With [ErrorCollect], the error of an
// assessment is only in its result.
func (s *Suite[T]) Run(ctx context.Context, subject T) (SuiteResult, error) {
	if s == nil || len(s.assessments) == 0 {
		return SuiteResult{}, fmt.Errorf("%w: uninitialized suite", ErrInvalidEvaluatorConfig)
	}
	result := SuiteResult{Results: make([]AssessmentResult, len(s.assessments))}
	runErr := runBounded(ctx, len(s.assessments), s.maxConcurrency, func(ctx context.Context, index int) error {
		assessment := s.assessments[index]
		observed := assessment.run(ctx, subject)
		result.Results[index] = observed
		if s.errorPolicy == ErrorFailFast && observed.Err != nil {
			return fmt.Errorf("eval: assessment %q: %w", assessment.ID(), observed.Err)
		}
		return nil
	})
	cause := ctx.Err()
	for index, assessment := range s.assessments {
		observed := result.Results[index]
		if observed.ID == "" || (cause != nil && observed.Status() == AssessmentNotEvaluated) {
			result.Results[index] = assessment.unevaluated(cause)
		}
	}
	if cause != nil {
		return result, cause
	}
	return result, runErr
}

func (s *Suite[T]) unevaluated(err error) SuiteResult {
	result := SuiteResult{Results: make([]AssessmentResult, len(s.assessments))}
	for index, assessment := range s.assessments {
		result.Results[index] = assessment.unevaluated(err)
	}
	return result
}

// SuiteResult holds one result for each assessment, in the order of the
// [Suite].
type SuiteResult struct {
	Results []AssessmentResult
}

func (s SuiteResult) Validate() error {
	if len(s.Results) == 0 {
		return fmt.Errorf("%w: suite result contains no assessments", ErrInvalidAssessment)
	}
	seen := make(map[AssessmentID]struct{}, len(s.Results))
	for _, result := range s.Results {
		if err := result.Validate(); err != nil {
			return err
		}
		if _, exists := seen[result.ID]; exists {
			return fmt.Errorf("%w: duplicate assessment result %q", ErrInvalidAssessment, result.ID)
		}
		seen[result.ID] = struct{}{}
	}
	return nil
}

func (s SuiteResult) Clone() (SuiteResult, error) {
	if err := s.Validate(); err != nil {
		return SuiteResult{}, err
	}
	return s.cloneValid(), nil
}

func (s SuiteResult) cloneValid() SuiteResult {
	s.Results = slices.Clone(s.Results)
	for index := range s.Results {
		s.Results[index] = s.Results[index].clone()
	}
	return s
}

func (s SuiteResult) Complete() bool {
	if len(s.Results) == 0 {
		return false
	}
	for _, result := range s.Results {
		if result.Status() != AssessmentCompleted {
			return false
		}
	}
	return true
}

func (s SuiteResult) Err() error {
	var failures []error
	for _, result := range s.Results {
		if result.Err != nil {
			failures = append(failures, fmt.Errorf("eval: assessment %q: %w", result.ID, result.Err))
		}
	}
	return errors.Join(failures...)
}

// Verdict returns [VerdictFail] if any report fails, or [VerdictPass] if one
// passes and none fails. It is unspecified if no report has a decision or an
// assessment did not complete.
func (s SuiteResult) Verdict() Verdict {
	if !s.Complete() {
		return VerdictUnspecified
	}
	verdict := VerdictUnspecified
	for _, result := range s.Results {
		switch result.Report.Verdict() {
		case VerdictFail:
			return VerdictFail
		case VerdictPass:
			verdict = VerdictPass
		}
	}
	return verdict
}
