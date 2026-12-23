package eval

import (
	"cmp"
	"fmt"
	"math"
)

// DistributionDelta compares a number over the cases that have it in both
// reports. Mean is the average of candidate minus baseline and is zero without
// such cases. BaselineOnly and CandidateOnly count the other cases.
type DistributionDelta struct {
	Mean          float64
	Matched       int
	BaselineOnly  int
	CandidateOnly int
}

// DecisionDelta compares verdicts over the cases that both reports decide.
// Incompatible counts the cases decided by different rules, such as different
// thresholds, which are not compared.
type DecisionDelta struct {
	Matched       int
	BaselineOnly  int
	CandidateOnly int
	Incompatible  int
	PassedDelta   int
}

func (d DecisionDelta) FailedDelta() int { return -d.PassedDelta }

// MetricComparison compares one metric of one assessment. A summary is nil if
// its report does not have the metric. The deltas cover only cases in both
// reports, but each summary covers all cases of its report.
type MetricComparison struct {
	AssessmentID     AssessmentID
	Metric           Metric
	Details          []DetailMetric
	Baseline         *MetricSummary
	Candidate        *MetricSummary
	ScoreDelta       DistributionDelta
	MeasurementDelta DistributionDelta
	DecisionDelta    DecisionDelta
}

// EvaluatedDelta counts a nil summary as zero cases.
func (m MetricComparison) EvaluatedDelta() int {
	var delta int
	if m.Candidate != nil {
		delta += m.Candidate.Evaluated
	}
	if m.Baseline != nil {
		delta -= m.Baseline.Evaluated
	}
	return delta
}

// Comparison holds the summaries of two reports and the differences by metric.
// It makes no claim about statistical significance.
type Comparison struct {
	Baseline  ExperimentSummary
	Candidate ExperimentSummary
	Metrics   []MetricComparison
}

func (c Comparison) EvaluatedDelta() int { return c.Candidate.Evaluated - c.Baseline.Evaluated }
func (c Comparison) ErrorDelta() int     { return c.Candidate.Errors - c.Baseline.Errors }

func comparableCases(baseline, candidate []CaseResult) error {
	if len(baseline) != len(candidate) {
		return fmt.Errorf("%w: case count differs: baseline %d, candidate %d", ErrInvalidComparison, len(baseline), len(candidate))
	}
	identities := make(map[CaseID]struct{}, len(candidate))
	for _, result := range candidate {
		identities[result.ID] = struct{}{}
	}
	for _, result := range baseline {
		if _, exists := identities[result.ID]; !exists {
			return fmt.Errorf("%w: candidate is missing case %q", ErrInvalidComparison, result.ID)
		}
	}
	return nil
}

type metricGroup struct {
	key   observationKey
	cases []caseObservation
}

type metricPair struct {
	baseline, candidate *MetricSummary
	left, right         []caseObservation
}

func (c *Comparison) pairMetrics(baseline, candidate []metricGroup) []metricPair {
	pairs := make([]metricPair, len(baseline), len(baseline)+len(candidate))
	baselineIndex := make(map[observationKey]int, len(baseline))
	for index, group := range baseline {
		baselineIndex[group.key] = index
		pairs[index] = metricPair{baseline: &c.Baseline.Metrics[index], left: group.cases}
	}
	for index, group := range candidate {
		matched, ok := baselineIndex[group.key]
		if !ok {
			matched = len(pairs)
			pairs = append(pairs, metricPair{})
		}
		pairs[matched].candidate = &c.Candidate.Metrics[index]
		pairs[matched].right = group.cases
	}
	return pairs
}

func (m metricPair) compare() (MetricComparison, error) {
	var baseline, candidate MetricSummary
	if m.baseline != nil {
		baseline = *m.baseline
	}
	if m.candidate != nil {
		candidate = *m.candidate
	}
	identity := cmp.Or(m.baseline, m.candidate)
	comparison := MetricComparison{
		AssessmentID: identity.AssessmentID, Metric: identity.Metric, Details: identity.Details,
		Baseline: m.baseline, Candidate: m.candidate,
	}
	byID := make(map[CaseID]*Report, len(m.right))
	for _, observation := range m.right {
		byID[observation.id] = observation.report
	}
	var scores, measurements exactMean
	decisions := &comparison.DecisionDelta
	for _, observation := range m.left {
		left, right := observation.report, byID[observation.id]
		if right == nil {
			continue
		}
		if left.Score != nil && right.Score != nil {
			scores.addDifference(left.Score.Float64(), right.Score.Float64())
		}
		if left.Measurement != nil && right.Measurement != nil {
			if math.IsInf(*right.Measurement-*left.Measurement, 0) {
				return MetricComparison{}, fmt.Errorf("%w: metric %q case %q difference overflows float64", ErrInvalidComparison, comparison.Metric, observation.id)
			}
			measurements.addDifference(*left.Measurement, *right.Measurement)
		}
		if left.Decision != nil && right.Decision != nil {
			if err := decisions.pair(*left, *right); err != nil {
				return MetricComparison{}, err
			}
		}
	}
	comparison.ScoreDelta = scores.delta(baseline.Scores.Count, candidate.Scores.Count)
	comparison.MeasurementDelta = measurements.delta(baseline.Measurements.Count, candidate.Measurements.Count)
	paired := decisions.Matched + decisions.Incompatible
	decisions.BaselineOnly = baseline.Passed + baseline.Failed - paired
	decisions.CandidateOnly = candidate.Passed + candidate.Failed - paired
	return comparison, nil
}

func (d *DecisionDelta) pair(baseline, candidate Report) error {
	baselineIdentity, err := canonicalIdentity(baseline.decisionRule())
	if err != nil {
		return err
	}
	candidateIdentity, err := canonicalIdentity(candidate.decisionRule())
	if err != nil {
		return err
	}
	if baselineIdentity != candidateIdentity {
		d.Incompatible++
		return nil
	}
	d.Matched++
	if baseline.Verdict() == VerdictPass {
		d.PassedDelta--
	}
	if candidate.Verdict() == VerdictPass {
		d.PassedDelta++
	}
	return nil
}
