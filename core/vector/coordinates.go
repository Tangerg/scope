package vector

import (
	"encoding/json/jsontext"
	"errors"
	"fmt"
	"math"
	"reflect"
	"strconv"

	"github.com/Tangerg/scope/core/internal/wirejson"
	"github.com/Tangerg/scope/jsonschema"
)

var ErrInvalidCoordinates = errors.New("vector: invalid coordinates")

// Coordinates contains measured, finite components. JSON null is unknown,
// so decoding it must not invent a measured zero component.
type Coordinates[T float32 | float64] []T

func (c Coordinates[T]) requireComponents() error {
	if len(c) == 0 {
		return fmt.Errorf("%w: missing components", ErrInvalidCoordinates)
	}
	return nil
}

func (c Coordinates[T]) Validate() error {
	if err := c.requireComponents(); err != nil {
		return err
	}
	for index, value := range c {
		if math.IsNaN(float64(value)) || math.IsInf(float64(value), 0) {
			return fmt.Errorf("%w: component %d must be finite", ErrInvalidCoordinates, index)
		}
	}
	return nil
}

// ValidateDirection rejects a vector whose components are all zero. Cosine
// compares directions, and a zero vector has none.
func (c Coordinates[T]) ValidateDirection() error {
	for _, value := range c {
		if value != 0 {
			return nil
		}
	}
	return fmt.Errorf("%w: a zero vector has no direction", ErrInvalidCoordinates)
}

func (c *Coordinates[T]) MarshalJSONTo(encoder *jsontext.Encoder) error {
	if err := c.Validate(); err != nil {
		return err
	}
	return wirejson.Encode(encoder, (*[]T)(c))
}

func (c *Coordinates[T]) UnmarshalJSONFrom(decoder *jsontext.Decoder) error {
	begin, err := decoder.ReadToken()
	if err != nil {
		return fmt.Errorf("%w: %w", ErrInvalidCoordinates, err)
	}
	if begin.Kind() != jsontext.KindBeginArray {
		return fmt.Errorf("%w: expected an array", ErrInvalidCoordinates)
	}
	// A JSON number that parses at the coordinate width is already finite.
	// Parsing at that width also avoids rounding float32 components twice.
	bits := reflect.TypeFor[T]().Bits()
	var values Coordinates[T]
	for decoder.PeekKind() == jsontext.KindNumber {
		raw, readErr := decoder.ReadValue()
		if readErr != nil {
			return fmt.Errorf("%w: %w", ErrInvalidCoordinates, readErr)
		}
		value, parseErr := strconv.ParseFloat(string(raw), bits)
		if parseErr != nil {
			return fmt.Errorf("%w: component %d: %w", ErrInvalidCoordinates, len(values), parseErr)
		}
		values = append(values, T(value))
	}
	end, err := decoder.ReadToken()
	if err != nil {
		return fmt.Errorf("%w: %w", ErrInvalidCoordinates, err)
	}
	if end.Kind() != jsontext.KindEndArray {
		return fmt.Errorf("%w: component %d must be a number", ErrInvalidCoordinates, len(values))
	}
	if err := values.requireComponents(); err != nil {
		return err
	}
	*c = values
	return nil
}

func (Coordinates[T]) JSONSchemaModel() any { return []T{} }

func (Coordinates[T]) JSONSchemaConstraints() jsonschema.Constraints {
	return jsonschema.Constraints{MinItems: new(uint64(1))}
}
