package vectorstore

import (
	"encoding/json/jsontext"
	"fmt"
	"math"

	"github.com/Tangerg/scope/jsonschema"
	"github.com/Tangerg/scope/jsonschema/jsoncodec"
)

const (
	MinRelevanceScore = 0.0
	MaxRelevanceScore = 1.0

	minimumCosineSimilarity = -1
	maximumCosineSimilarity = 1
	// Engines compute cosine in float32 over thousands of dimensions, so an
	// exact duplicate can measure slightly above one.
	cosineRoundingTolerance = 1e-3
)

// Score is a relevance in [0, 1]. It keeps the order of the native values it is
// mapped from, and it is not comparable across providers or search modes.
type Score float64

func (s Score) Float64() float64 { return float64(s) }

func (s Score) Validate() error {
	value := float64(s)
	if !(value >= MinRelevanceScore && value <= MaxRelevanceScore) {
		return fmt.Errorf("%w: must be finite and in [%.1f, %.1f], got %v",
			ErrInvalidScore, MinRelevanceScore, MaxRelevanceScore, value)
	}
	return nil
}

func (s *Score) MarshalJSONTo(encoder *jsontext.Encoder) error {
	if err := s.Validate(); err != nil {
		return err
	}
	return jsoncodec.Encode(encoder, (*float64)(s))
}

func (s *Score) UnmarshalJSONFrom(decoder *jsontext.Decoder) error {
	return jsoncodec.Admit(decoder, (*float64)(s), ErrInvalidScore, "score", func(value *float64) error {
		return Score(*value).Validate()
	})
}

// ScoreFromValue clamps a finite score to [0, 1]. Any other value becomes NaN,
// which [Score.Validate] rejects.
func ScoreFromValue(value float64) Score {
	if math.IsNaN(value) || math.IsInf(value, 0) {
		return Score(math.NaN())
	}
	return Score(min(MaxRelevanceScore, max(MinRelevanceScore, value)))
}

// ScoreFromCosineSimilarity maps [-1, 1] to [0, 1]. A value at most 0.001
// outside that range maps to the nearest end, and any other to NaN.
func ScoreFromCosineSimilarity(similarity float64) Score {
	if math.IsNaN(similarity) ||
		similarity < minimumCosineSimilarity-cosineRoundingTolerance ||
		similarity > maximumCosineSimilarity+cosineRoundingTolerance {
		return Score(math.NaN())
	}
	similarity = min(maximumCosineSimilarity, max(minimumCosineSimilarity, similarity))
	return ScoreFromValue(
		(similarity - minimumCosineSimilarity) /
			(maximumCosineSimilarity - minimumCosineSimilarity),
	)
}

// ScoreFromCosineDistance maps one minus the cosine similarity, in [0, 2], to
// [0, 1] with the tolerance of [ScoreFromCosineSimilarity].
func ScoreFromCosineDistance(distance float64) Score {
	return ScoreFromCosineSimilarity(maximumCosineSimilarity - distance)
}

// ScoreFromDistance maps a finite distance d of at least zero to 1/(1+d), and
// any other value to NaN.
func ScoreFromDistance(distance float64) Score {
	if distance < 0 || math.IsNaN(distance) || math.IsInf(distance, 0) {
		return Score(math.NaN())
	}
	return Score(1 / (1 + distance))
}

// ScoreFromInnerProduct maps the inner product x to (1 + x/(1+|x|)) / 2, so
// orthogonal vectors score 0.5. The mapping still separates adjacent float32
// products in the hundreds of millions.
func ScoreFromInnerProduct(product float64) Score {
	if math.IsNaN(product) || math.IsInf(product, 0) {
		return Score(math.NaN())
	}
	tail := 0.5 / (1 + math.Abs(product))
	if product < 0 {
		return Score(tail)
	}
	return Score(1 - tail)
}

// ScoreFromNegativeInnerProductDistance maps the distance -x of an inner
// product x with [ScoreFromInnerProduct].
func ScoreFromNegativeInnerProductDistance(distance float64) Score {
	return ScoreFromInnerProduct(-distance)
}

// ScoreFromOneMinusInnerProductDistance maps the distance 1-x of an inner
// product x with [ScoreFromInnerProduct].
func ScoreFromOneMinusInnerProductDistance(distance float64) Score {
	return ScoreFromInnerProduct(1 - distance)
}

func (Score) JSONSchemaModel() any { return float64(0) }

func (Score) JSONSchemaConstraints() jsonschema.Constraints {
	return jsonschema.Constraints{Minimum: new(MinRelevanceScore), Maximum: new(MaxRelevanceScore)}
}
