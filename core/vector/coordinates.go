package vector

import (
	"encoding/json/jsontext"
	jsonv2 "encoding/json/v2"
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

func (c Coordinates[T]) Validate() error {
	if len(c) == 0 {
		return fmt.Errorf("%w: missing components", ErrInvalidCoordinates)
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

func (c *Coordinates[T]) UnmarshalJSON(data []byte) error {
	// JSON supplies one complete value. Parsing it at T's width rejects null
	// and rounds float32 coordinates directly to their destination precision.
	bits := reflect.TypeFor[T]().Bits()
	component := jsonv2.UnmarshalFunc(func(raw []byte, dest *T) error {
		number, err := strconv.ParseFloat(string(raw), bits)
		if err != nil {
			return err
		}
		*dest = T(number)
		return nil
	})
	var values []T
	if err := jsonv2.Unmarshal(data, &values, jsonv2.WithUnmarshalers(component)); err != nil {
		return fmt.Errorf("%w: %w", ErrInvalidCoordinates, err)
	}
	candidate := Coordinates[T](values)
	if err := candidate.Validate(); err != nil {
		return err
	}
	*c = candidate
	return nil
}

func (Coordinates[T]) JSONSchemaModel() any { return []T{} }

func (Coordinates[T]) JSONSchemaConstraints() jsonschema.Constraints {
	return jsonschema.Constraints{MinItems: new(uint64(1))}
}
