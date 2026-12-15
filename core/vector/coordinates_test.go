package vector_test

import (
	jsonv2 "encoding/json/v2"
	"errors"
	"math"
	"slices"
	"testing"

	"github.com/Tangerg/scope/core/vector"
	"github.com/Tangerg/scope/jsonschema"
)

func TestCoordinatesRequireMeasuredNumericComponents(t *testing.T) {
	t.Run("float32", testCoordinateJSON[float32])
	t.Run("float64", testCoordinateJSON[float64])
}

func testCoordinateJSON[T float32 | float64](t *testing.T) {
	t.Helper()
	schema, schemaErr := jsonschema.For[vector.Coordinates[T]]()
	if schemaErr != nil {
		t.Fatal(schemaErr)
	}
	if schema.Validate([]byte("[]")) == nil || schema.Validate([]byte("[0]")) != nil {
		t.Fatalf("unexpected vector schema: %s", schema.JSON())
	}

	for _, raw := range []string{`null`, `[]`, `[1,null]`, `["1"]`, `[true]`, `[1e1000]`} {
		coordinates := vector.Coordinates[T]{3, 4}
		if err := jsonv2.Unmarshal([]byte(raw), &coordinates); !errors.Is(err, vector.ErrInvalidCoordinates) {
			t.Fatalf("decode %s: %v; want invalid coordinates", raw, err)
		}
		if !slices.Equal(coordinates, vector.Coordinates[T]{3, 4}) {
			t.Fatalf("failed decode changed previous coordinates: %v", coordinates)
		}
	}
	var coordinates vector.Coordinates[T]
	if err := jsonv2.Unmarshal([]byte(`[0,1.25]`), &coordinates); err != nil {
		t.Fatal(err)
	}
	raw, err := jsonv2.Marshal(coordinates)
	if err != nil || string(raw) != `[0,1.25]` {
		t.Fatalf("explicit zero round trip = %s, %v", raw, err)
	}
	for _, value := range []vector.Coordinates[T]{nil, {}, {T(math.NaN())}, {T(math.Inf(1))}} {
		if _, err := jsonv2.Marshal(value); !errors.Is(err, vector.ErrInvalidCoordinates) {
			t.Fatalf("marshal %v: %v; want invalid coordinates", value, err)
		}
	}
}

func TestCoordinatesWithoutDirectionAreRejected(t *testing.T) {
	for _, zero := range []vector.Coordinates[float32]{{0}, {0, 0, 0}, {float32(math.Copysign(0, -1)), 0}} {
		if err := zero.ValidateDirection(); !errors.Is(err, vector.ErrInvalidCoordinates) {
			t.Fatalf("%v.ValidateDirection() = %v, want invalid coordinates", zero, err)
		}
	}
	if err := (vector.Coordinates[float32]{0, math.SmallestNonzeroFloat32}).ValidateDirection(); err != nil {
		t.Fatalf("a vector with one nonzero component has a direction: %v", err)
	}
}

func TestCoordinatesRoundAtDestinationPrecision(t *testing.T) {
	// Just above the float32 midpoint. Rounding via float64 would select 1.
	wire := []byte(`[1.00000005960464477539062500000001,-0]`)
	var narrow vector.Coordinates[float32]
	if err := jsonv2.Unmarshal(wire, &narrow); err != nil {
		t.Fatal(err)
	}
	if narrow[0] != math.Nextafter32(1, 2) || !math.Signbit(float64(narrow[1])) {
		t.Fatalf("float32 coordinates = %v", narrow)
	}
	var wide vector.Coordinates[float64]
	if err := jsonv2.Unmarshal(wire, &wide); err != nil {
		t.Fatal(err)
	}
	if wide[0] != 1+0x1p-24 || !math.Signbit(wide[1]) {
		t.Fatalf("float64 coordinates = %v", wide)
	}
}

func BenchmarkDecodeEmbeddingCoordinates(b *testing.B) {
	values := make([]float64, 1536)
	for i := range values {
		values[i] = float64(i%127-63) / 128
	}
	wire, err := jsonv2.Marshal(values)
	if err != nil {
		b.Fatal(err)
	}
	b.ReportAllocs()
	for b.Loop() {
		var coordinates vector.Coordinates[float64]
		if decodeErr := jsonv2.Unmarshal(wire, &coordinates); decodeErr != nil {
			b.Fatal(decodeErr)
		}
	}
}
