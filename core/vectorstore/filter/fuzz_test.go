package filter_test

import (
	"testing"

	"github.com/Tangerg/scope/core/vectorstore/filter"
)

func FuzzParse(f *testing.F) {
	for _, seed := range []string{
		`category == 'tech'`,
		`year >= 2020 and published == true`,
		`tags in ('go', 'ai')`,
		`profile['author'] like 'A%'`,
		`not (deleted is null)`,
		``,
		`field ==`,
	} {
		f.Add(seed)
	}

	f.Fuzz(func(t *testing.T, input string) {
		expr, err := filter.Parse(input)
		if err != nil {
			return
		}
		if expr.IsZero() {
			t.Fatal("Parse succeeded without a predicate")
		}
		if validationErr := expr.Validate(); validationErr != nil {
			t.Fatalf("Parse returned an invalid expression: %v", validationErr)
		}
		equivalent, err := filter.Parse(expr.String())
		if err != nil || !expr.Equal(equivalent) {
			t.Fatalf("canonical expression did not round-trip: %v", err)
		}
	})
}
