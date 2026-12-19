package filter_test

import (
	"math"
	"strings"
	"testing"

	"github.com/Tangerg/scope/core/metadata"
	"github.com/Tangerg/scope/core/modeltest"
	"github.com/Tangerg/scope/core/vectorstore/filter"
)

func TestConstructorsBuildRichImmutableNodes(t *testing.T) {
	expr := filter.And(
		filter.EQ("category", "tech"),
		filter.In("year", []int{2024, 2025}),
	)
	if err := expr.Validate(); err != nil {
		t.Fatal(err)
	}
	if expr.Operator() != filter.OpAnd {
		t.Fatalf("operator = %q, want and", expr.Operator())
	}
	left := expr.Left()
	if left.Operator() != filter.OpEqual {
		t.Fatalf("left = %#v, want equality", expr.Left())
	}
	literal, err := left.Literal()
	if err != nil || literal.Kind() != filter.LiteralString || literal.Text() != "tech" {
		t.Fatalf("literal = %#v, %v", literal, err)
	}

	right := expr.Right()
	if right.Operator() != filter.OpIn {
		t.Fatalf("right = %v, want IN", expr.Right())
	}
	list, err := right.List()
	if err != nil {
		t.Fatal(err)
	}
	literals := list.Literals()
	literals[0] = filter.NewLiteral(0)
	if first, _ := list.First(); first.Text() != "2024" {
		t.Fatal("Literals exposed mutable list ownership")
	}
}

func TestParseReturnsValidatedCanonicalTree(t *testing.T) {
	expr, err := filter.Parse(`not (not (year >= 2020))`)
	if err != nil {
		t.Fatal(err)
	}
	if expr.Operator() != filter.OpGreaterEqual {
		t.Fatalf("parsed = %T %#v, want optimized comparison", expr, expr)
	}
	if expr.Start().Line != 1 || expr.Start().Column == 0 {
		t.Fatalf("parsed position = %v, want source position", expr.Start())
	}
	if expr.String() != "year >= 2020" {
		t.Fatalf("String() = %q", expr.String())
	}
}

func TestParseRejectsSemanticError(t *testing.T) {
	if _, err := filter.Parse(`name like 42`); err == nil {
		t.Fatal("LIKE with a numeric pattern must fail during Parse")
	}
}

func TestExpressionEqualityIgnoresSourcePosition(t *testing.T) {
	parsed, err := filter.Parse(`category == 'tech'`)
	if err != nil {
		t.Fatal(err)
	}
	built := filter.EQ("category", "tech")
	if !parsed.Equal(built) || !built.Equal(parsed) {
		t.Fatal("equivalent parsed and constructed expressions must be equal")
	}
}

func TestProgrammaticCompositePositionsRemainZero(t *testing.T) {
	parsed, err := filter.Parse(`category == 'tech'`)
	if err != nil {
		t.Fatal(err)
	}
	programmatic := filter.Not(parsed)
	if programmatic.Start() != (filter.Position{}) || programmatic.End() != (filter.Position{}) {
		t.Fatalf("programmatic position = %s..%s, want zero positions", programmatic.Start(), programmatic.End())
	}
}

func TestValidateRejectsInvalidConstructedValues(t *testing.T) {
	tests := map[string]filter.Predicate{
		"numeric identifier":   filter.EQ(filter.NewIdent("123"), 1),
		"keyword identifier":   filter.EQ(filter.NewIdent("and"), 1),
		"fractional index":     filter.EQ(filter.Index("field", 1.5), "value"),
		"negative index":       filter.EQ(filter.Index("field", -1), "value"),
		"oversized index":      filter.EQ(filter.Index("field", uint64(math.MaxUint64)), "value"),
		"non-finite number":    filter.EQ("score", math.NaN()),
		"numeric LIKE pattern": filter.Like("name", filter.NewLiteral(42)),
	}

	for name, expr := range tests {
		t.Run(name, func(t *testing.T) {
			if err := expr.Validate(); err == nil {
				t.Fatal("Validate returned nil error")
			}
		})
	}
}

func TestValidateNumericIndexBoundaries(t *testing.T) {
	if err := filter.EQ(filter.Index("items", int64(math.MaxInt64)), "value").Validate(); err != nil {
		t.Fatalf("max int64 index: %v", err)
	}
	if err := filter.EQ(filter.Index("items", uint64(math.MaxInt64)+1), "value").Validate(); err == nil {
		t.Fatal("Validate accepted an index above max int64")
	}
}

func TestNumericLiteralPreservesIntegerPrecision(t *testing.T) {
	literal := filter.NewLiteral(uint64(math.MaxUint64))
	if literal.Text() != "18446744073709551615" {
		t.Fatalf("Text = %q, want exact uint64 text", literal.Text())
	}
}

func TestNewLiteralCanonicalizesNegativeZero(t *testing.T) {
	literal := filter.NewLiteral(math.Copysign(0, -1))
	if literal.Text() != "0" {
		t.Fatalf("Text = %q, want 0", literal.Text())
	}
}

func TestComparisonInverseIsImmutable(t *testing.T) {
	original := filter.GT("score", 10)
	inverse, err := original.Inverse()
	if err != nil {
		t.Fatal(err)
	}
	if original.Operator() != filter.OpGreater || inverse.Operator() != filter.OpOr {
		t.Fatalf("operators = %s, %s", original.Operator(), inverse.Operator())
	}
	if _, err := filter.And(filter.EQ("a", 1), filter.EQ("b", 2)).Inverse(); err == nil || !strings.Contains(err.Error(), "inverse") {
		t.Fatalf("logical inverse error = %v", err)
	}
}

func TestComparisonInverseIncludesNullDomain(t *testing.T) {
	for _, predicate := range []filter.Predicate{filter.LT("x", 5), filter.LE("x", 5), filter.GT("x", 5), filter.GE("x", 5)} {
		inverse, err := predicate.Inverse()
		if err != nil {
			t.Fatal(err)
		}
		for _, values := range []map[string]any{{}, {"x": nil}, {"x": 4}, {"x": 5}, {"x": 6}, {"x": "invalid"}} {
			got, gotErr := filter.Match(inverse, modeltest.Metadata(t, values))
			want, wantErr := filter.Match(filter.Not(predicate), modeltest.Metadata(t, values))
			if got != want || (gotErr == nil) != (wantErr == nil) {
				t.Fatalf("%s on %v: got %v %v, want %v %v", predicate, values, got, gotErr, want, wantErr)
			}
		}
	}
}

func TestPredicateOwnsSelectorAndList(t *testing.T) {
	ids := []filter.Literal{filter.NewLiteral(42), filter.NewLiteral(43)}
	base := filter.Index("teams", 0)
	selector := filter.Index(base, "id")
	selected := filter.In(selector, ids)
	ids[0] = filter.NewLiteral(404)
	list, err := selected.List()
	if err != nil {
		t.Fatal(err)
	}
	list.Literals()[0] = filter.NewLiteral(500)
	path, err := selected.Path()
	if err != nil {
		t.Fatal(err)
	}
	path[0] = filter.PathSegment{}
	sibling := filter.Index(base, "name")
	if !sibling.Equal(filter.Index(filter.Index("teams", 0), "name")) || selected.String() != "teams[0]['id'] in (42, 43)" {
		t.Fatalf("mutating inputs or projections changed the predicate: %s", selected)
	}
	got, err := filter.Match(selected, modeltest.Metadata(t, map[string]any{"teams": []any{map[string]any{"id": 42}}}))
	if err != nil || !got {
		t.Fatalf("matching owned values = %v, %v", got, err)
	}
}

func TestReassigningInputsCannotChangeExistingPredicates(t *testing.T) {
	path := filter.Index("tags", 0)
	leaf := filter.EQ(path, "red")
	parent := filter.Not(leaf)
	path = filter.Index(path, 1)
	leaf = filter.And(parent, filter.EQ(path, "blue"))
	if err := leaf.Validate(); err != nil || parent.String() != "not (tags[0] == 'red')" {
		t.Fatalf("reassigning inputs changed an existing predicate: %s, %v", parent, err)
	}
}

func TestPredicateFoldsRepeatedOperandsBeforeTranslation(t *testing.T) {
	shared := sharedPredicate(64)
	if err := shared.Validate(); err != nil || shared.Operator() != filter.OpEqual || !shared.Left().IsZero() || !shared.Right().IsZero() {
		t.Fatalf("shared comparison would be expanded: %v", err)
	}
	if !shared.Equal(sharedPredicate(64)) || shared.String() != filter.EQ("tenant", "red").String() {
		t.Fatal("sharing changed the meaning of the repeated comparison")
	}
	for _, tenant := range []string{"red", "blue"} {
		matched, err := filter.Match(shared, modeltest.Metadata(t, map[string]any{"tenant": tenant}))
		if err != nil || matched != (tenant == "red") {
			t.Fatalf("shared predicate for %q = %v, %v", tenant, matched, err)
		}
	}
}

func sharedPredicate(levels int) filter.Predicate {
	predicate := filter.EQ("tenant", "red")
	for range levels {
		predicate = filter.And(predicate, predicate)
	}
	return predicate
}

func TestSharedBranchesMustFitExpandedTree(t *testing.T) {
	// Each round makes two different parents of the previous term. A depth
	// check alone accepts exponentially large wire queries.
	p := filter.EQ("tenant", "red")
	for range 13 {
		left := filter.And(p, filter.EQ("a", "1"))
		right := filter.And(p, filter.EQ("b", "2"))
		p = filter.Or(left, right)
	}
	if err := p.Validate(); err != nil || p.Left().Left() != p.Right().Left() {
		t.Fatalf("shared subtree was not retained: %v", err)
	}
	if ok, err := filter.Match(p, modeltest.Metadata(t, map[string]any{"tenant": "red", "a": "1"})); err != nil || !ok {
		t.Fatalf("admitted shared predicate = %v, %v", ok, err)
	}
	oversized := filter.And(p, filter.Not(p))
	if oversized.IsZero() || oversized.Validate() == nil || oversized.String() != "" {
		t.Fatal("unbounded expansion admitted")
	}
	if _, err := oversized.MarshalText(); err == nil {
		t.Fatal("oversized expression serialized")
	}
	if ok, err := filter.Match(oversized, metadata.Map{}); err == nil || ok {
		t.Fatalf("oversized predicate = %v, %v", ok, err)
	}
}

func TestCanonicalNegationsStayWithinParserDepth(t *testing.T) {
	p := filter.EQ("tenant", "red")
	for range 1023 {
		p = filter.Not(p)
	}
	text, err := p.MarshalText()
	if err != nil {
		t.Fatal(err)
	}
	var decoded filter.Predicate
	if err := decoded.UnmarshalText(text); err != nil || !decoded.Equal(filter.Not(filter.EQ("tenant", "red"))) {
		t.Fatalf("deep negation failed round trip: %v, %v", decoded, err)
	}
}
