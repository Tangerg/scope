package postgres

import (
	sdkpgvector "github.com/pgvector/pgvector-go"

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

// Operator returns the distance operator of pgvector. It panics if the metric
// is invalid.
func (d DistanceMetric) Operator() string {
	operator, _ := d.nativeProjection()
	if operator == "" {
		panic("invalid constructed distance metric")
	}
	return operator
}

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

func (d DistanceMetric) vector(values []float64, width int) (sdkpgvector.Vector, error) {
	narrowed, err := vectorstore.Narrow(values, width)
	if err != nil {
		return sdkpgvector.Vector{}, err
	}
	if d == DistanceCosine {
		if err := vectorstore.RequireDirection(narrowed); err != nil {
			return sdkpgvector.Vector{}, err
		}
	}
	return sdkpgvector.NewVector(narrowed), nil
}

// IndexOpClass returns the operator class of pgvector for an index. It panics
// if the metric is invalid.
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
