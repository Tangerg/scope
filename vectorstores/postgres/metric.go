package postgres

import (
	pgvec "github.com/pgvector/pgvector-go"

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

// score maps a native distance totally; Core rejects the invalid ones it
// yields. Construction admits only the three metrics, so cosine is the
// remaining case.
func (d DistanceMetric) score(distance float64) vectorstore.Score {
	switch d {
	case DistanceL2:
		return vectorstore.ScoreFromDistance(distance)
	case DistanceIP:
		return vectorstore.ScoreFromNegativeInnerProductDistance(distance)
	default:
		return vectorstore.ScoreFromCosineDistance(distance)
	}
}

// vector narrows coordinates to the native width; pgvector has no cosine
// distance from a zero vector.
func (d DistanceMetric) vector(values []float64, width int) (pgvec.Vector, error) {
	narrowed, err := vectorstore.Narrow(values, width)
	if err != nil {
		return pgvec.Vector{}, err
	}
	if d == DistanceCosine {
		if err := vectorstore.RequireDirection(narrowed); err != nil {
			return pgvec.Vector{}, err
		}
	}
	return pgvec.NewVector(narrowed), nil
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
