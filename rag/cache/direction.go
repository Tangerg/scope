package cache

import (
	"math"

	"github.com/Tangerg/scope/core/vector"
)

// Direction owns a finite, nonzero embedding for cosine lookup and insertion.
// A miss can retain the same value without reading the encoder's buffer again.
type Direction struct {
	scaled      vector.Coordinates[float64]
	squaredNorm float64
}

// NewDirection snapshots coordinates supplied by the caller.
func NewDirection(coordinates vector.Coordinates[float64]) (Direction, error) {
	if err := coordinates.Validate(); err != nil {
		return Direction{}, err
	}
	return scaleDirection(make(vector.Coordinates[float64], len(coordinates)), coordinates)
}

// Scaling bounds the squared norm to [1, dimension]. A private finite
// source may also serve as the destination.
func scaleDirection(dst, values vector.Coordinates[float64]) (Direction, error) {
	if err := values.ValidateDirection(); err != nil {
		return Direction{}, err
	}
	var scale float64
	for _, value := range values {
		magnitude := math.Abs(value)
		if magnitude <= scale {
			continue
		}
		scale = magnitude
	}
	var squared float64
	for i, value := range values {
		x := value / scale
		dst[i] = x
		squared += x * x
	}
	return Direction{scaled: dst, squaredNorm: squared}, nil
}

// Unit returns detached unit coordinates for indexes that require them.
func (d Direction) Unit() vector.Coordinates[float64] {
	values := make(vector.Coordinates[float64], len(d.scaled))
	norm := math.Sqrt(d.squaredNorm)
	for i, value := range d.scaled {
		values[i] = value / norm
	}
	return values
}

// A single square root on the product avoids rounding each side of a
// perfect match separately. The scope has already fixed the common width.
func (d Direction) cosine(other Direction) float64 {
	var dot float64
	for i, x := range d.scaled {
		dot += x * other.scaled[i]
	}
	return dot / math.Sqrt(d.squaredNorm*other.squaredNorm)
}
