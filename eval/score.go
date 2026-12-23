package eval

import (
	"fmt"
	"math"

	"github.com/Tangerg/scope/core/metadata"
	"github.com/Tangerg/scope/jsonschema"
)

// Score is a quality from 0 to 1, where higher is better.
type Score float64

const (
	minimumScore        = 0
	maximumScore        = 1
	thresholdParameter  = "threshold"
	thresholdPolicyName = "threshold"
)

func NewScore(value float64) (Score, error) {
	score := Score(value)
	if err := score.Validate(); err != nil {
		return 0, err
	}
	return score, nil
}

func (s Score) Float64() float64 { return float64(s) }

func (s Score) Validate() error {
	value := s.Float64()
	if math.IsNaN(value) || math.IsInf(value, 0) || value < minimumScore || value > maximumScore {
		return fmt.Errorf("%w: must be between %d and %d", ErrInvalidScore, minimumScore, maximumScore)
	}
	return nil
}

// Decide returns a decision that passes if s is at least threshold.
func (s Score) Decide(threshold Score) (Decision, error) {
	if err := s.Validate(); err != nil {
		return Decision{}, err
	}
	if err := threshold.Validate(); err != nil {
		return Decision{}, fmt.Errorf("eval: threshold: %w", err)
	}
	var parameters metadata.Map
	if err := parameters.Set(thresholdParameter, threshold); err != nil {
		return Decision{}, fmt.Errorf("eval: threshold identity: %w", err)
	}
	decision := Decision{Policy: Policy{Name: thresholdPolicyName}, Parameters: parameters, Verdict: VerdictFail}
	if s >= threshold {
		decision.Verdict = VerdictPass
	}
	return decision, nil
}

func (Score) JSONSchemaConstraints() jsonschema.Constraints {
	return jsonschema.Constraints{Minimum: new(float64(minimumScore)), Maximum: new(float64(maximumScore))}
}
