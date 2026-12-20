package decision

import (
	"encoding/json/jsontext"
	"fmt"
	"math"
	"unicode/utf8"

	"github.com/Tangerg/scope/jsonschema"
	"github.com/Tangerg/scope/jsonschema/jsoncodec"
)

const (
	minimumProbability = 0.0
	maximumProbability = 1.0
)

// Probability is a model estimate in the closed interval [0, 1].
type Probability float64

func (Probability) JSONSchemaModel() any { return float64(0) }

func (Probability) JSONSchemaConstraints() jsonschema.Constraints {
	return jsonschema.Constraints{Minimum: new(minimumProbability), Maximum: new(maximumProbability)}
}

func (p Probability) Validate() error {
	if !(p >= minimumProbability && p <= maximumProbability) {
		return fmt.Errorf("%w: probability must be finite and between zero and one", ErrInvalidResponse)
	}
	return nil
}

func (p *Probability) MarshalJSONTo(encoder *jsontext.Encoder) error {
	if err := p.Validate(); err != nil {
		return err
	}
	return jsoncodec.Encode(encoder, (*float64)(p))
}

func (p *Probability) UnmarshalJSONFrom(decoder *jsontext.Decoder) error {
	return jsoncodec.Admit(decoder, (*float64)(p), ErrInvalidResponse, "probability", func(value *float64) error {
		return Probability(*value).Validate()
	})
}

// Answer holds one question's outcome. Exactly one variant is present.
type Answer struct {
	Name string `json:"name"`
	// Predicate is the probability of yes. It may be explicitly zero.
	Predicate *Probability  `json:"predicate,omitzero"`
	Choice    *ChoiceAnswer `json:"choice,omitzero"`
	Score     *ScoreAnswer  `json:"score,omitzero"`
	Refusal   *Refusal      `json:"refusal,omitzero"`
}

type ChoiceAnswer struct {
	Option string `json:"option"`
	// Confidence is separately reported by the model. An absent confidence
	// or option probability leaves that estimate unknown.
	Confidence    *Probability           `json:"confidence,omitzero"`
	Probabilities map[string]Probability `json:"probabilities,omitzero"`
}

type ScoreAnswer struct {
	// Value is the model's estimated position, possibly between levels.
	Value         *float64            `json:"value"`
	Confidence    *Probability        `json:"confidence,omitzero"`
	Probabilities map[int]Probability `json:"probabilities,omitzero"`
}

func (s ScoreAnswer) Validate() error {
	if s.Value == nil || math.IsNaN(*s.Value) || math.IsInf(*s.Value, 0) || *s.Value < 0 {
		return fmt.Errorf("%w: score requires a finite nonnegative value", ErrInvalidResponse)
	}
	for level := range s.Probabilities {
		if level < 0 {
			return fmt.Errorf("%w: score probability requires a nonnegative level", ErrInvalidResponse)
		}
	}
	return validateEstimates(s.Confidence, s.Probabilities)
}

// Refusal is the model's explicit refusal to answer one question.
type Refusal struct {
	Reason string `json:"reason,omitzero"`
}

func (a Answer) Validate() error {
	if !validName(a.Name) {
		return fmt.Errorf("%w: answer name must be nonempty, trimmed UTF-8", ErrInvalidResponse)
	}
	return a.validateValue()
}

func (a Answer) validateValue() error {
	if !exactlyOne(a.Predicate != nil, a.Choice != nil, a.Score != nil, a.Refusal != nil) {
		return fmt.Errorf("%w: answer requires exactly one variant", ErrInvalidResponse)
	}
	switch {
	case a.Predicate != nil:
		return a.Predicate.Validate()
	case a.Choice != nil:
		if !validName(a.Choice.Option) {
			return fmt.Errorf("%w: selected option must be nonempty, trimmed UTF-8", ErrInvalidResponse)
		}
		for option := range a.Choice.Probabilities {
			if !validName(option) {
				return fmt.Errorf("%w: probability option must be nonempty, trimmed UTF-8", ErrInvalidResponse)
			}
		}
		return validateEstimates(a.Choice.Confidence, a.Choice.Probabilities)
	case a.Score != nil:
		return a.Score.Validate()
	case !utf8.ValidString(a.Refusal.Reason):
		return fmt.Errorf("%w: refusal reason must be valid UTF-8", ErrInvalidResponse)
	}
	return nil
}

func (a Answer) validateFor(question wireQuestion) error {
	if a.Name != question.Name {
		return fmt.Errorf("%w: answer %q does not match question %q", ErrInvalidResponse, a.Name, question.Name)
	}
	if err := a.validateValue(); err != nil {
		return err
	}
	switch {
	case a.Refusal != nil, a.Predicate != nil && question.Predicate != nil:
	case a.Choice != nil && question.Choice != nil:
		if _, offered := question.Choice.Options[a.Choice.Option]; !offered {
			return fmt.Errorf("%w: selected option was not offered", ErrInvalidResponse)
		}
		for option := range a.Choice.Probabilities {
			if _, offered := question.Choice.Options[option]; !offered {
				return fmt.Errorf("%w: probability reported for an option that was not offered", ErrInvalidResponse)
			}
		}
	case a.Score != nil && question.Score != nil:
		levels := len(question.Score.Levels)
		if *a.Score.Value > float64(levels-1) {
			return fmt.Errorf("%w: score exceeds the highest rubric level", ErrInvalidResponse)
		}
		for level := range a.Score.Probabilities {
			if level >= levels {
				return fmt.Errorf("%w: probability reported for a level outside the rubric", ErrInvalidResponse)
			}
		}
	default:
		return fmt.Errorf("%w: answer variant does not match the question", ErrInvalidResponse)
	}
	return nil
}

func (a *Answer) MarshalJSONTo(encoder *jsontext.Encoder) error {
	if err := a.Validate(); err != nil {
		return err
	}
	return jsoncodec.Encode(encoder, (*wireAnswer)(a))
}

func (a *Answer) UnmarshalJSONFrom(decoder *jsontext.Decoder) error {
	return jsoncodec.Admit(decoder, (*wireAnswer)(a), ErrInvalidResponse, "answer", func(candidate *wireAnswer) error {
		return Answer(*candidate).Validate()
	})
}

type wireAnswer Answer

func (Answer) JSONSchemaModel() any { return wireAnswer{} }

func validateEstimates[K comparable](confidence *Probability, probabilities map[K]Probability) error {
	if confidence != nil {
		if err := confidence.Validate(); err != nil {
			return fmt.Errorf("confidence: %w", err)
		}
	}
	for _, probability := range probabilities {
		if err := probability.Validate(); err != nil {
			return err
		}
	}
	return nil
}
