package filter_test

import (
	jsonv2 "encoding/json/v2"
	"strconv"
	"strings"
	"testing"

	"github.com/Tangerg/scope/core/modeltest"
	"github.com/Tangerg/scope/core/vectorstore"
	"github.com/Tangerg/scope/core/vectorstore/filter"
)

func TestParseOptimizerBooleanIdentities(t *testing.T) {
	tests := []struct {
		name   string
		input  string
		expect filter.Predicate
	}{
		{
			name:   "triple negation",
			input:  `not not not active == true`,
			expect: filter.Not(filter.EQ("active", true)),
		},
		{
			name:   "and idempotence",
			input:  `a == 1 and a == 1`,
			expect: filter.EQ("a", 1),
		},
		{
			name:   "or idempotence",
			input:  `a == 1 or a == 1`,
			expect: filter.EQ("a", 1),
		},
		{
			name:   "and absorption",
			input:  `a == 1 and (a == 1 or b == 2)`,
			expect: filter.EQ("a", 1),
		},
		{
			name:   "or absorption reversed",
			input:  `(b == 2 and a == 1) or a == 1`,
			expect: filter.EQ("a", 1),
		},
		{
			name:  "associative deduplication",
			input: `(a == 1 and b == 2) and a == 1`,
			expect: filter.And(
				filter.EQ("a", 1),
				filter.EQ("b", 2),
			),
		},
		{
			name:   "deep absorption",
			input:  `a == 1 and (b == 2 or (c == 3 or a == 1))`,
			expect: filter.EQ("a", 1),
		},
		{
			name:  "commutative clause absorption",
			input: `(a == 1 or b == 2) and (b == 2 or a == 1 or c == 3)`,
			expect: filter.Or(
				filter.EQ("a", 1),
				filter.EQ("b", 2),
			),
		},
		{
			name:  "factor conjunction",
			input: `(a == 1 and b == 2) or (a == 1 and c == 3)`,
			expect: filter.And(
				filter.EQ("a", 1),
				filter.Or(filter.EQ("b", 2), filter.EQ("c", 3)),
			),
		},
		{
			name:  "factor disjunction",
			input: `(a == 1 or b == 2) and (a == 1 or c == 3)`,
			expect: filter.Or(
				filter.EQ("a", 1),
				filter.And(filter.EQ("b", 2), filter.EQ("c", 3)),
			),
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			actual, err := filter.Parse(tt.input)
			if err != nil {
				t.Fatal(err)
			}
			for _, a := range []int{0, 1} {
				for _, b := range []int{0, 2} {
					for _, c := range []int{0, 3} {
						values := map[string]any{"a": a, "b": b, "c": c, "active": true}
						got, err := filter.Match(actual, modeltest.Metadata(t, values))
						want, wantErr := filter.Match(tt.expect, modeltest.Metadata(t, values))
						if err != nil || wantErr != nil || got != want {
							t.Fatalf("%s: got %v, %v; want %v, %v", tt.input, got, err, want, wantErr)
						}
					}
				}
			}
		})
	}
}

// A conjunction hidden behind a double negation at every link belongs to one
// maximal AND group. The optimizer must collapse every eliminable NOT NOT and
// deduplicate the group once, matching the equivalent flat chain.
func TestParseOptimizerCollapsesNestedDoubleNegation(t *testing.T) {
	const n = 6
	nested, err := filter.Parse(nestedDoubleNegationChain(n))
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(nested.String(), "not") {
		t.Fatalf("optimized nested chain retains a negation: %s", nested.String())
	}
	flat, err := filter.Parse(longConjunction(n))
	if err != nil {
		t.Fatal(err)
	}
	for mask := range 1 << n {
		values := make(map[string]any, n)
		for index := range n {
			key := "k" + strconv.Itoa(index)
			if mask&(1<<index) != 0 {
				values[key] = index
			} else {
				values[key] = index + 100
			}
		}
		got, gotErr := filter.Match(nested, modeltest.Metadata(t, values))
		want, wantErr := filter.Match(flat, modeltest.Metadata(t, values))
		if got != want || (gotErr == nil) != (wantErr == nil) {
			t.Fatalf("mask %d: nested=%v,%v flat=%v,%v", mask, got, gotErr, want, wantErr)
		}
	}
}

func TestValidateDoesNotRewriteProgrammaticPredicate(t *testing.T) {
	left, right := filter.EQ("a", 1), filter.EQ("a", 1)
	predicate := filter.And(left, right)

	if err := predicate.Validate(); err != nil {
		t.Fatal(err)
	}
	if predicate.Operator() != filter.OpAnd || predicate.Left() != left || predicate.Right() != right {
		t.Fatal("Validate rewrote the caller-owned predicate")
	}
}

func TestParseOptimizerPreservesMembershipOperands(t *testing.T) {
	predicate, err := filter.Parse(`status in ('active', 'active', 'paused')`)
	if err != nil {
		t.Fatal(err)
	}
	list, err := predicate.List()
	if err != nil {
		t.Fatal(err)
	}
	values := list.Literals()
	if len(values) != 3 || values[0].Text() != "active" || values[1].Text() != "active" {
		t.Fatalf("membership values = %#v, want source order and duplicates preserved", values)
	}
}

func TestFilterRoundTripPreservesEvaluationErrors(t *testing.T) {
	for _, predicate := range []filter.Predicate{
		filter.Or(filter.And(filter.GT("bad", 0), filter.EQ("a", 1)), filter.EQ("a", 1)),
		filter.And(filter.Or(filter.GT("bad", 0), filter.EQ("a", 1)), filter.EQ("a", 1)),
		filter.Or(filter.And(filter.GT("bad", 0), filter.EQ("a", 1)), filter.And(filter.EQ("a", 1), filter.EQ("b", 2))),
	} {
		encoded, err := jsonv2.Marshal(vectorstore.SearchOptions{Filter: predicate})
		if err != nil {
			t.Fatal(err)
		}
		var options vectorstore.SearchOptions
		if err := jsonv2.Unmarshal(encoded, &options); err != nil {
			t.Fatal(err)
		}
		for _, a := range []int{0, 1} {
			values := map[string]any{"a": a, "b": 2, "bad": "invalid"}
			before, beforeErr := filter.Match(predicate, modeltest.Metadata(t, values))
			after, afterErr := filter.Match(options.Filter, modeltest.Metadata(t, values))
			if before != after || beforeErr == nil || afterErr == nil || beforeErr.Error() != afterErr.Error() {
				t.Fatalf("roundtrip: %v %v -> %v %v", before, beforeErr, after, afterErr)
			}
		}
	}
}

func TestParseDeduplicationPreservesBoundedDepth(t *testing.T) {
	var group func(int, int) string
	group = func(first, count int) string {
		if count == 1 {
			return "n == " + strconv.Itoa(first)
		}
		half := count / 2
		return "(" + group(first, half) + " or " + group(first+half, count-half) + ")"
	}
	predicate, err := filter.Parse(group(0, 1025) + " or n == 0")
	if err != nil {
		t.Fatal(err)
	}
	if err := predicate.Validate(); err != nil {
		t.Fatalf("normalization produced an invalid predicate: %v", err)
	}
	if again, err := filter.Parse(predicate.String()); err != nil || !again.Equal(predicate) {
		t.Fatalf("normalized filter did not round trip: %v", err)
	}
}

func TestParseDeduplicatesExposedTermsInSourceOrder(t *testing.T) {
	predicate, err := filter.Parse(`a == 1 and b == 2 and c == 3 and ((a == 1 and d == 4) or (a == 1 and d == 4)) and c == 3`)
	if err != nil {
		t.Fatal(err)
	}
	if got := predicate.String(); got != "a == 1 and b == 2 and c == 3 and d == 4" {
		t.Fatalf("normalized predicate = %q", got)
	}
}
