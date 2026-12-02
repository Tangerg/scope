package postgres

import (
	"errors"
	"math"

	pgvec "github.com/pgvector/pgvector-go"

	corevector "github.com/Tangerg/scope/core/vector"
	"github.com/Tangerg/scope/core/vectorstore"
)

type DistanceMetric string

const (
	DistanceCosine DistanceMetric = "cosine"
	DistanceL2     DistanceMetric = "l2"
	DistanceIP     DistanceMetric = "ip"
)

func (d DistanceMetric) Valid() bool {
	operator, _ := d.nativeProjection()
	return operator != ""
}

func (d DistanceMetric) String() string { return string(d) }

// Operator returns the pgwire distance operator and panics for an invalid metric.
func (d DistanceMetric) Operator() string {
	operator, _ := d.nativeProjection()
	if operator == "" {
		panic("invalid constructed distance metric")
	}
	return operator
}

func (d DistanceMetric) Score(value float64) (vectorstore.Score, error) {
	if math.IsNaN(value) || math.IsInf(value, 0) {
		return 0, errors.New("postgres: non-finite native distance")
	}
	switch d {
	case DistanceCosine:
		score := vectorstore.ScoreFromCosineDistance(value)
		return score, score.Validate()
	case DistanceL2:
		if value < 0 {
			return 0, errors.New("postgres: negative Euclidean distance")
		}
		return vectorstore.ScoreFromDistance(value), nil
	case DistanceIP:
		return vectorstore.ScoreFromNegativeInnerProductDistance(value), nil
	}
	return 0, errors.New("postgres: invalid native distance metric")
}

// Vector projects coordinates to the native width and single precision.
func (d DistanceMetric) Vector(values []float64, width int) (pgvec.Vector, error) {
	if !d.Valid() {
		return pgvec.Vector{}, errors.New("postgres: invalid native distance metric")
	}
	if width <= 0 {
		return pgvec.Vector{}, errors.New("postgres: vector dimensions disagree with native schema")
	}
	if err := vectorstore.RequireWidth(corevector.Coordinates[float64](values), width); err != nil {
		return pgvec.Vector{}, err
	}
	narrowed := corevector.Coordinates[float32](corevector.Float32(values))
	for index, value := range values {
		if value != 0 && narrowed[index] == 0 {
			return pgvec.Vector{}, errors.New("postgres: vector is not representable in float32")
		}
	}
	if err := d.validateNativeCoordinates(narrowed); err != nil {
		return pgvec.Vector{}, err
	}
	return pgvec.NewVector(narrowed), nil
}

func (d DistanceMetric) validateNativeCoordinates(values corevector.Coordinates[float32]) error {
	if err := values.Validate(); err != nil {
		return err
	}
	if d == DistanceCosine {
		return values.ValidateDirection()
	}
	return nil
}

// IndexOpClass returns the native vector index class and panics for an invalid metric.
func (d DistanceMetric) IndexOpClass() string {
	_, opclass := d.nativeProjection()
	if opclass == "" {
		panic("invalid constructed distance metric")
	}
	return opclass
}

func (d DistanceMetric) nativeProjection() (operator, opclass string) {
	switch d {
	case DistanceCosine:
		return "<=>", "vector_cosine_ops"
	case DistanceL2:
		return "<->", "vector_l2_ops"
	case DistanceIP:
		return "<#>", "vector_ip_ops"
	}
	return "", ""
}
