// Package ranking evaluates ranked outputs against graded relevance judgments.
package ranking

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"math"
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/Tangerg/scope/core/metadata"
	"github.com/Tangerg/scope/eval"
)

const (
	metricNamespace = "ranking"
	metricCutoffKey = "cutoff"
)

// ErrInvalidSample identifies a ranking or judgment set that cannot define one
// deterministic relevance calculation.
var ErrInvalidSample = errors.New("eval/ranking: invalid sample")

type Metric string

const (
	// MetricPrecision measures relevant results among the admitted ranking.
	MetricPrecision Metric = "precision"
	// MetricRecall measures admitted relevant results among all relevant items.
	MetricRecall Metric = "recall"
	// MetricReciprocalRank rewards the rank of the first relevant result.
	MetricReciprocalRank Metric = "reciprocal_rank"
	// MetricAveragePrecision averages precision at every relevant result.
	MetricAveragePrecision Metric = "average_precision"
	// MetricNDCG preserves graded relevance while discounting later ranks.
	MetricNDCG Metric = "ndcg"
)

func (m Metric) Validate() error {
	switch m {
	case MetricPrecision, MetricRecall, MetricReciprocalRank, MetricAveragePrecision, MetricNDCG:
		return nil
	default:
		return fmt.Errorf("%w: unsupported ranking metric %q", eval.ErrInvalidMetric, m)
	}
}

func (m Metric) reportMetric(cutoff int) (eval.Metric, error) {
	parameters := metadata.Map{}
	if err := parameters.Set(metricCutoffKey, cutoff); err != nil {
		return eval.Metric{}, err
	}
	return eval.NewMetric(eval.MetricConfig{
		Namespace: metricNamespace, Name: eval.MetricName(m), Parameters: parameters,
	})
}

// Judgment assigns a non-negative relevance grade to one ranked identity. A
// positive grade is relevant for binary metrics; NDCG uses the full grade.
type Judgment struct {
	Identity  string  `json:"identity"`
	Relevance float64 `json:"relevance"`
}

// Sample contains one observed ranking and its relevance judgments. Ranking
// identities without a judgment are treated as having zero relevance.
type Sample struct {
	Ranking   []string   `json:"ranking,omitzero"`
	Judgments []Judgment `json:"judgments"`
}

// NewSample snapshots identities and judgments before validating their unique
// correlation.
func NewSample(ranking []string, judgments []Judgment) (Sample, error) {
	sample := Sample{Ranking: slices.Clone(ranking), Judgments: slices.Clone(judgments)}
	if err := sample.Validate(); err != nil {
		return Sample{}, err
	}
	return sample, nil
}

func (s Sample) Clone() Sample {
	s.Ranking = slices.Clone(s.Ranking)
	s.Judgments = slices.Clone(s.Judgments)
	return s
}

func (s Sample) Validate() error {
	_, err := s.relevance()
	return err
}

type relevanceSet struct {
	grades   map[string]float64
	positive int
}

func (s Sample) relevance() (relevanceSet, error) {
	seen := make(map[string]struct{}, len(s.Ranking))
	for index, identity := range s.Ranking {
		if err := validateIdentity(identity); err != nil {
			return relevanceSet{}, fmt.Errorf("%w: ranking[%d] %w", ErrInvalidSample, index, err)
		}
		if _, exists := seen[identity]; exists {
			return relevanceSet{}, fmt.Errorf("%w: ranking contains duplicate identity %q", ErrInvalidSample, identity)
		}
		seen[identity] = struct{}{}
	}

	relevance := relevanceSet{grades: make(map[string]float64, len(s.Judgments))}
	for index, judgment := range s.Judgments {
		if err := validateIdentity(judgment.Identity); err != nil {
			return relevanceSet{}, fmt.Errorf("%w: judgments[%d].identity %w", ErrInvalidSample, index, err)
		}
		if _, exists := relevance.grades[judgment.Identity]; exists {
			return relevanceSet{}, fmt.Errorf("%w: judgments contains duplicate identity %q", ErrInvalidSample, judgment.Identity)
		}
		if math.IsNaN(judgment.Relevance) || math.IsInf(judgment.Relevance, 0) || judgment.Relevance < 0 {
			return relevanceSet{}, fmt.Errorf("%w: judgments[%d].relevance must be finite and non-negative", ErrInvalidSample, index)
		}
		relevance.grades[judgment.Identity] = judgment.Relevance
		if judgment.Relevance > 0 {
			relevance.positive++
		}
	}
	if relevance.positive == 0 {
		return relevanceSet{}, fmt.Errorf("%w: at least one positive relevance judgment is required", ErrInvalidSample)
	}
	return relevance, nil
}

func validateIdentity(identity string) error {
	if !utf8.ValidString(identity) {
		return errors.New("must be valid UTF-8")
	}
	if identity == "" || identity != strings.TrimSpace(identity) {
		return errors.New("must be non-empty without surrounding whitespace")
	}
	return nil
}

func (r relevanceSet) count(ranking []string) int {
	count := 0
	for _, identity := range ranking {
		if r.grades[identity] > 0 {
			count++
		}
	}
	return count
}

func (r relevanceSet) precisionAt(ranking []string, cutoff int) float64 {
	return float64(r.count(ranking)) / float64(cutoff)
}

func (r relevanceSet) recallAt(ranking []string) float64 {
	return float64(r.count(ranking)) / float64(r.positive)
}

func (r relevanceSet) reciprocalRank(ranking []string) float64 {
	for index, identity := range ranking {
		if r.grades[identity] > 0 {
			return 1 / float64(index+1)
		}
	}
	return 0
}

func (r relevanceSet) averagePrecisionAt(ranking []string, cutoff int) float64 {
	hits := 0
	total := 0.0
	for index, identity := range ranking {
		if r.grades[identity] <= 0 {
			continue
		}
		hits++
		total += float64(hits) / float64(index+1)
	}
	return total / float64(min(r.positive, cutoff))
}

func discountedGain(relevance float64, rank int) float64 {
	return relevance / math.Log2(float64(rank+1))
}

func (r relevanceSet) ndcgAt(ranking []string, cutoff int) float64 {
	ideal := make([]float64, 0, r.positive)
	for _, grade := range r.grades {
		if grade > 0 {
			ideal = append(ideal, grade)
		}
	}
	slices.SortFunc(ideal, func(left, right float64) int { return cmp.Compare(right, left) })
	// NDCG is scale invariant. Normalize before discounting or summing so
	// finite grades cannot overflow or lose their ratio through underflow.
	scale := ideal[0]
	dcg := 0.0
	for index, identity := range ranking {
		dcg += discountedGain(r.grades[identity]/scale, index+1)
	}
	idcg := 0.0
	for index, grade := range ideal[:min(cutoff, len(ideal))] {
		idcg += discountedGain(grade/scale, index+1)
	}
	// DCG cannot exceed IDCG, but when near-equal grades are misordered the
	// rounded sums can, which would reject a valid ranking as an invalid Score.
	return min(1, dcg/idcg)
}

func (m Metric) score(ranking []string, relevance relevanceSet, cutoff int) float64 {
	switch m {
	case MetricPrecision:
		return relevance.precisionAt(ranking, cutoff)
	case MetricRecall:
		return relevance.recallAt(ranking)
	case MetricReciprocalRank:
		return relevance.reciprocalRank(ranking)
	case MetricAveragePrecision:
		return relevance.averagePrecisionAt(ranking, cutoff)
	case MetricNDCG:
		return relevance.ndcgAt(ranking, cutoff)
	default:
		return 0
	}
}

// Config configures one deterministic ranking evaluator. Cutoff is required
// and positive. A nil Threshold produces a score without a pass/fail verdict.
type Config struct {
	Metric    Metric
	Cutoff    int
	Threshold *eval.Score
}

func (c Config) validate() error {
	if err := c.Metric.Validate(); err != nil {
		return fmt.Errorf("%w: metric: %w", eval.ErrInvalidEvaluatorConfig, err)
	}
	if c.Cutoff <= 0 {
		return fmt.Errorf("%w: cutoff must be positive", eval.ErrInvalidEvaluatorConfig)
	}
	return nil
}

func (c Config) threshold() (*eval.Score, error) {
	if c.Threshold == nil {
		return nil, nil
	}
	threshold := *c.Threshold
	if err := threshold.Validate(); err != nil {
		return nil, fmt.Errorf("%w: threshold: %w", eval.ErrInvalidEvaluatorConfig, err)
	}
	return &threshold, nil
}

type Evaluator struct {
	metric       Metric
	cutoff       int
	threshold    *eval.Score
	reportMetric eval.Metric
}

// NewEvaluator copies Threshold so later caller mutation cannot change decisions.
func NewEvaluator(config Config) (*Evaluator, error) {
	if err := config.validate(); err != nil {
		return nil, err
	}
	threshold, err := config.threshold()
	if err != nil {
		return nil, err
	}
	reportMetric, err := config.Metric.reportMetric(config.Cutoff)
	if err != nil {
		return nil, fmt.Errorf("%w: report metric: %w", eval.ErrInvalidEvaluatorConfig, err)
	}
	return &Evaluator{
		metric: config.Metric, cutoff: config.Cutoff, threshold: threshold, reportMetric: reportMetric,
	}, nil
}

func (e *Evaluator) Evaluate(ctx context.Context, sample Sample) (eval.Report, error) {
	if err := ctx.Err(); err != nil {
		return eval.Report{}, err
	}
	relevance, err := sample.relevance()
	if err != nil {
		return eval.Report{}, err
	}
	ranking := sample.Ranking[:min(e.cutoff, len(sample.Ranking))]
	value := e.metric.score(ranking, relevance, e.cutoff)
	score, err := eval.NewScore(value)
	if err != nil {
		return eval.Report{}, fmt.Errorf("eval/ranking: calculate %s: %w", e.reportMetric, err)
	}
	var decision *eval.Decision
	if e.threshold != nil {
		decided, err := score.Decide(*e.threshold)
		if err != nil {
			return eval.Report{}, fmt.Errorf("eval/ranking: verdict: %w", err)
		}
		decision = &decided
	}
	report := eval.Report{Metric: e.reportMetric, Decision: decision, Score: &score}
	if err := report.Validate(); err != nil {
		return eval.Report{}, err
	}
	return report, nil
}

var _ eval.Evaluator[Sample] = (*Evaluator)(nil)
