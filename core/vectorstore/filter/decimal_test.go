package filter

import (
	"encoding/json"
	"errors"
	"math"
	"testing"

	"github.com/Tangerg/scope/core/metadata"
)

func TestNumericComparisonPreservesDecimalMagnitude(t *testing.T) {
	for _, test := range []struct {
		left, right string
		order       int
	}{
		{"1e1000001", "1", 1},
		{"1e-1000001", "0", 1},
		{"-1e1000001", "-1", -1},
		{"-1e-1000001", "0", -1},
		{"0e1000001", "-0e-1000001", 0},
		{"1e9223372036854775808", "1e9223372036854775807", 1},
		{"1e-9223372036854775809", "1e-9223372036854775808", -1},
		{"12e999999999999999999999", "1.2e1000000000000000000000", 0},
		{"0.00012e9223372036854775811", "1.2e9223372036854775807", 0},
		{"120e-9223372036854775809", "1.2e-9223372036854775807", 0},
		{"1E+00000000000000000000001", "10", 0},
		{"-0e999999999999999999999999", "0", 0},
		{"1000", "1e3", 0},
		{"0.00120", "12e-4", 0},
		{"-12.00", "-1.2e1", 0},
		{"1.0001", "1.001", -1},
		{"1.2", "1.2001", -1},
		{"9.99", "10", -1},
		{"-9.99", "-10", 1},
		{"18446744073709551615", "18446744073709551614", 1},
		{"0.10000000000000000001", "0.1", 1},
	} {
		t.Run(test.left+"_versus_"+test.right, func(t *testing.T) {
			order := compareDecimals(test.left, test.right)
			if order != test.order {
				t.Fatalf("compare(%s, %s) = %d, want %d", test.left, test.right, order, test.order)
			}
			reverse := compareDecimals(test.right, test.left)
			if reverse != -test.order {
				t.Fatalf("reverse comparison = %d, want %d", reverse, -test.order)
			}
		})
	}
}

func TestMatchRejectsMalformedStoredNumbers(t *testing.T) {
	predicate := mustParse(t, "n > 0")
	for _, raw := range []string{"invalid", "1e+", "01", "1/2", "0x1"} {
		facts := metadata.Map{"n": json.RawMessage(raw)}
		if matched, err := Match(predicate, facts); matched || !errors.Is(err, metadata.ErrInvalidValue) {
			t.Errorf("stored %s = %v, %v", raw, matched, err)
		}
	}
}

func TestNumericComparisonPreservesJSONFloatWidths(t *testing.T) {
	for _, test := range []struct {
		name      string
		value     any
		predicate string
	}{
		{"float32 decimal", float32(0.1), "n == 0.1"},
		{"float64 decimal", float64(0.1), "n == 0.1"},
		{"promoted float32", float64(float32(0.1)), "n > 0.1"},
		{"minimum float32", float32(math.SmallestNonzeroFloat32), "n == 1e-45"},
		{"minimum float64", float64(math.SmallestNonzeroFloat64), "n == 5e-324"},
		{"maximum float32", float32(math.MaxFloat32), "n == 3.4028235e38"},
		{"maximum float64", float64(math.MaxFloat64), "n == 1.7976931348623157e308"},
		{"negative zero", math.Copysign(0, -1), "n == 0"},
		{"integer precision", uint64(9007199254740993), "n > 9007199254740992"},
	} {
		t.Run(test.name, func(t *testing.T) {
			if !mustMatch(t, mustParse(t, test.predicate), map[string]any{"n": test.value}) {
				t.Fatalf("%s with %v (%T) did not match", test.predicate, test.value, test.value)
			}
		})
	}
}

func TestMatchPreservesLargeExponentNumbers(t *testing.T) {
	positive := mustParse(t, "n > 0")
	negative := mustParse(t, "n < 0")
	for _, number := range []json.Number{"1e1000001", "1e-1000001", "1e999999999999999999999999"} {
		values := map[string]any{"n": number}
		if !mustMatch(t, positive, values) || mustMatch(t, negative, values) {
			t.Errorf("positive JSON number %s was not ordered above zero", number)
		}
	}
}

func BenchmarkMatchLargeExponent(b *testing.B) {
	predicate, err := Parse("n > 0")
	if err != nil {
		b.Fatal(err)
	}
	facts := metadata.Map{"n": json.RawMessage("1e1000000")}
	b.ReportAllocs()
	for b.Loop() {
		matched, err := Match(predicate, facts)
		if err != nil || !matched {
			b.Fatalf("Match = %t, %v", matched, err)
		}
	}
}
