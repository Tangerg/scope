package filter_test

import (
	"strconv"
	"strings"
	"testing"

	"github.com/Tangerg/scope/core/modeltest"
	"github.com/Tangerg/scope/core/vectorstore/filter"
)

func BenchmarkMatch(b *testing.B) {
	ids := make([]int, 256)
	for i := range ids {
		ids[i] = i
	}
	values := modeltest.Metadata(b, map[string]any{"tenant": "red", "account": map[string]any{"id": 42}})
	for _, test := range []struct {
		name      string
		predicate filter.Predicate
	}{
		{"single", filter.EQ("tenant", "red")},
		{"nested", filter.EQ(filter.Index("account", "id"), 42)},
		{"short_circuit", filter.Or(filter.EQ("tenant", "red"), filter.In(filter.Index("account", "id"), ids))},
	} {
		b.Run(test.name, func(b *testing.B) {
			b.ReportAllocs()
			for b.Loop() {
				if matched, err := filter.Match(test.predicate, values); err != nil || !matched {
					b.Fatalf("Match = %t, %v", matched, err)
				}
			}
		})
	}
}

func BenchmarkParse(b *testing.B) {
	benchmarks := []struct {
		name   string
		source string
	}{
		{name: "comparison", source: `category == 'tech'`},
		{name: "compound", source: `(category == 'tech' and year >= 2024) or title like 'Go%'`},
	}

	for _, benchmark := range benchmarks {
		b.Run(benchmark.name, func(b *testing.B) {
			b.ReportAllocs()
			for b.Loop() {
				if _, err := filter.Parse(benchmark.source); err != nil {
					b.Fatal(err)
				}
			}
		})
	}
}

// longConjunction builds a flat chain of n distinct comparisons joined by AND.
// Parse normalizes it, so this exercises the optimizer's deduplication path
// on the left-deep tree the parser produces.
func longConjunction(n int) string {
	var source strings.Builder
	for index := range n {
		if index != 0 {
			source.WriteString(" and ")
		}
		source.WriteString("k")
		source.WriteString(strconv.Itoa(index))
		source.WriteString(" == ")
		source.WriteString(strconv.Itoa(index))
	}
	return source.String()
}

// BenchmarkParseConjunctionChain measures the normalization cost against chain
// length; the per-atom cost reveals whether that normalization grows faster
// than linearly in the number of operands.
func BenchmarkParseConjunctionChain(b *testing.B) {
	for _, n := range []int{250, 500, 1000} {
		source := longConjunction(n)
		b.Run(strconv.Itoa(n), func(b *testing.B) {
			b.ReportAllocs()
			for b.Loop() {
				if _, err := filter.Parse(source); err != nil {
					b.Fatal(err)
				}
			}
		})
	}
}

// nestedDoubleNegationChain builds k0==0 and not not (k1==1 and not not (...)),
// hiding the growing conjunction behind a double negation at every link. Each
// NOT NOT is eliminable, so the maximal AND group spans the whole chain; this is
// the shape that re-flattened and re-deduplicated at every level before the
// optimizer penetrated double negations while collecting the group.
func nestedDoubleNegationChain(n int) string {
	var source strings.Builder
	for index := range n {
		if index != 0 {
			source.WriteString(" and not not (")
		}
		source.WriteString("k")
		source.WriteString(strconv.Itoa(index))
		source.WriteString(" == ")
		source.WriteString(strconv.Itoa(index))
	}
	source.WriteString(strings.Repeat(")", n-1))
	return source.String()
}

// Each link adds three recursive levels, so the cases stay below the parser's
// depth bound while exercising deduplication through nested negations.
func BenchmarkParseNestedDoubleNegationChain(b *testing.B) {
	for _, n := range []int{64, 128, 256} {
		source := nestedDoubleNegationChain(n)
		b.Run(strconv.Itoa(n), func(b *testing.B) {
			b.ReportAllocs()
			for b.Loop() {
				if _, err := filter.Parse(source); err != nil {
					b.Fatal(err)
				}
			}
		})
	}
}

func BenchmarkSharedPredicate(b *testing.B) {
	predicate := sharedPredicate(14)
	equivalent := sharedPredicate(14)
	values := modeltest.Metadata(b, map[string]any{"tenant": "red"})
	b.Run("Match", func(b *testing.B) {
		for b.Loop() {
			if ok, err := filter.Match(predicate, values); !ok || err != nil {
				b.Fatal(err)
			}
		}
	})
	b.Run("Equal", func(b *testing.B) {
		for b.Loop() {
			if !predicate.Equal(equivalent) {
				b.Fatal("equivalent predicate differs")
			}
		}
	})
}

func BenchmarkMembership(b *testing.B) {
	ids := make([]int, 256)
	for i := range ids {
		ids[i] = i
	}
	predicate := filter.In("id", ids)
	list, err := predicate.List()
	if err != nil {
		b.Fatal(err)
	}
	values := modeltest.Metadata(b, map[string]any{"id": ids[len(ids)-1]})
	b.Run("build", func(b *testing.B) {
		for b.Loop() {
			if err := filter.In("id", ids).Validate(); err != nil {
				b.Fatal(err)
			}
		}
	})
	b.Run("values", func(b *testing.B) {
		for b.Loop() {
			if got, err := list.Values(); err != nil || len(got.([]int64)) != len(ids) {
				b.Fatalf("Values returned %T, %v", got, err)
			}
		}
	})
	b.Run("last", func(b *testing.B) {
		for b.Loop() {
			if ok, err := filter.Match(predicate, values); err != nil || !ok {
				b.Fatalf("Match = %t, %v", ok, err)
			}
		}
	})
}
