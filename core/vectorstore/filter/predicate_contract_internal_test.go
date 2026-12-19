package filter

import (
	"math"
	"testing"
)

func TestOperatorVocabulary(t *testing.T) {
	tests := []struct {
		op     Operator
		name   string
		binary bool
		unary  bool
	}{
		{OpEqual, "EQ", true, false},
		{OpNotEqual, "NE", true, false},
		{OpLess, "LT", true, false},
		{OpLessEqual, "LE", true, false},
		{OpGreater, "GT", true, false},
		{OpGreaterEqual, "GE", true, false},
		{OpAnd, "AND", true, false},
		{OpOr, "OR", true, false},
		{OpNot, "NOT", false, true},
		{OpIn, "IN", true, false},
		{OpHas, "HAS", true, false},
		{OpLike, "LIKE", true, false},
		{OpIs, "IS", true, false},
		{Operator("invalid"), "INVALID", false, false},
	}

	for _, tt := range tests {
		if got := tt.op.Name(); got != tt.name {
			t.Errorf("%q.Name() = %q, want %q", tt.op, got, tt.name)
		}
		if got := tt.op.IsBinaryOperator(); got != tt.binary {
			t.Errorf("%q.IsBinaryOperator() = %t, want %t", tt.op, got, tt.binary)
		}
		if got := tt.op.IsUnaryOperator(); got != tt.unary {
			t.Errorf("%q.IsUnaryOperator() = %t, want %t", tt.op, got, tt.unary)
		}
		if tt.op.String() != string(tt.op) {
			t.Errorf("%q string/identity helpers are inconsistent", tt.op)
		}
	}

	if !OpEqual.IsEqualityOperator() || !OpLess.IsOrderingOperator() ||
		!OpGreaterEqual.IsComparisonOperator() || !OpAnd.IsLogicalOperator() ||
		!OpIn.IsMembershipOperator() || !OpHas.IsMembershipOperator() ||
		!OpHas.IsMatchingOperator() || !OpIs.IsNullOperator() {
		t.Fatal("operator category helper rejected a member")
	}
	if OpLike.IsEqualityOperator() || OpOr.IsOrderingOperator() ||
		OpNot.IsComparisonOperator() || OpEqual.IsLogicalOperator() ||
		OpAnd.IsMembershipOperator() || OpAnd.IsMatchingOperator() || OpEqual.IsNullOperator() {
		t.Fatal("operator category helper accepted a non-member")
	}
}

func TestStringLiteralVocabulary(t *testing.T) {
	stringLiteral := NewLiteral("scope")
	if !stringLiteral.IsString() || stringLiteral.IsNumber() || stringLiteral.IsBool() || stringLiteral.IsNull() {
		t.Fatal("string literal kind helpers are inconsistent")
	}
	if got, err := stringLiteral.AsString(); err != nil || got != "scope" {
		t.Fatalf("AsString() = %q, %v", got, err)
	}
	if _, err := stringLiteral.AsNumber(); err == nil {
		t.Fatal("AsNumber accepted a string")
	}
	if _, err := stringLiteral.AsBool(); err == nil {
		t.Fatal("AsBool accepted a string")
	}
	if _, err := (Literal{}).AsString(); err == nil {
		t.Fatal("AsString accepted a zero literal")
	}
	if _, err := (Literal{}).AsNumber(); err == nil {
		t.Fatal("AsNumber accepted a zero literal")
	}
	if _, err := (Literal{}).AsBool(); err == nil {
		t.Fatal("AsBool accepted a zero literal")
	}
}

func TestNumericAndBooleanLiteralVocabulary(t *testing.T) {
	numberLiteral := NewLiteral(42)
	if got, err := numberLiteral.AsNumber(); err != nil || got.String() != "42" {
		t.Fatalf("AsNumber() = %v, %v", got, err)
	}
	precise := Literal{kind: LiteralNumber, text: "9007199254740993"}
	if got, err := precise.AsNumber(); err != nil || got.String() != precise.text {
		t.Fatalf("AsNumber() lost precision: %v, %v", got, err)
	}
	huge := Literal{kind: LiteralNumber, text: "1e400"}
	if got, err := huge.AsNumber(); err != nil || got.String() != huge.text {
		t.Fatalf("AsNumber() rejected exact large exponent: %v, %v", got, err)
	}
	if _, err := NewLiteral(math.Inf(1)).AsNumber(); err == nil {
		t.Fatal("AsNumber accepted an invalid number")
	}
	boolLiteral := NewLiteral(true)
	if !boolLiteral.IsBool() {
		t.Fatal("bool literal not recognized")
	}
	if got, err := boolLiteral.AsBool(); err != nil || !got {
		t.Fatalf("AsBool() = %t, %v", got, err)
	}
	stringLiteral := NewLiteral("scope")
	nullLiteral := Literal{kind: LiteralNull, text: "null"}
	if !nullLiteral.IsNull() || nullLiteral.IsSameKind(stringLiteral) || !stringLiteral.IsSameKind(NewLiteral("other")) {
		t.Fatal("literal kind comparison is inconsistent")
	}
	if (Literal{}).IsSameKind(stringLiteral) || stringLiteral.IsSameKind(Literal{}) {
		t.Fatal("zero literal kinds must not match")
	}
}

func TestLiteralAndListConstructors(t *testing.T) {
	stringLiteral := NewLiteral("scope")
	if got := NewLiteral(stringLiteral); got != stringLiteral {
		t.Fatal("NewLiteral did not preserve an existing literal")
	}
	type priority int32
	lists := []ListLiteral{
		NewListLiteral([]int{1}), NewListLiteral([]int8{1}), NewListLiteral([]int16{1}), NewListLiteral([]int32{1}), NewListLiteral([]int64{1}),
		NewListLiteral([]uint{1}), NewListLiteral([]uint8{1}), NewListLiteral([]uint16{1}), NewListLiteral([]uint32{1}), NewListLiteral([]uint64{1}),
		NewListLiteral([]float32{1}), NewListLiteral([]float64{1}), NewListLiteral([]string{"a"}), NewListLiteral([]bool{true}),
		NewListLiteral([]Literal{stringLiteral}), NewListLiteral([]priority{1}),
	}
	for _, list := range lists {
		if first, err := list.First(); err != nil || list.Len() != 1 || first.Text() == "" {
			t.Fatalf("new list = %v, %v", list, err)
		}
	}
	if err := In("priority", []priority{1, 2}).Validate(); err != nil {
		t.Fatal(err)
	}
}

func TestSemanticConstructorsCoverVocabulary(t *testing.T) {
	ident := NewIdent("field")
	index := Index("metadata", "author")
	nested := Index(index, 0)
	fromIdent := Index(ident, NewLiteral("key"))
	if !fromIdent.Equal(Index("field", "key")) || !nested.Equal(Index(Index("metadata", "author"), 0)) || !index.Equal(Index("metadata", "author")) {
		t.Fatal("indexing changed its selector")
	}

	expressions := []Predicate{
		EQ("name", "scope"), NE("name", "other"),
		LT("rank", 10), LE("rank", 10), GT("rank", 1), GE("rank", 1),
		In("tag", []string{"go", "ai"}), Like("name", "ly%"),
		IsNull("deleted_at"), IsNotNull("created_at"),
		And(EQ("a", 1), EQ("b", 2)), Or(EQ("a", 1), EQ("b", 2)),
		Not(EQ("disabled", true)), EQ(nested, "scope"),
	}
	for _, expr := range expressions {
		if err := expr.Validate(); err != nil {
			t.Fatalf("Validate(%T) = %v", expr, err)
		}
	}
}

func TestSemanticNodePositionsAndEquality(t *testing.T) {
	parsed, err := Parse("\n  not (field['key'] in ('x', 'y'))")
	if err != nil {
		t.Fatal(err)
	}
	expected := Not(In(Index("field", "key"), []string{"x", "y"}))
	if !parsed.Equal(expected) || parsed.Start().String() != "2:3" || parsed.End().Line != 2 || parsed.End().Column <= parsed.Start().Column {
		t.Fatalf("expression = %v at %s..%s", parsed, parsed.Start(), parsed.End())
	}
	child := parsed.Right()
	selector, err := child.Selector()
	if err != nil || !selector.Equal(Index("field", "key")) || selector.Start() != child.Start() || selector.End().Column <= selector.Start().Column {
		t.Fatalf("selector = %v at %s..%s, %v", selector, selector.Start(), selector.End(), err)
	}
	list, err := child.List()
	if err != nil || !list.Equal(NewListLiteral([]string{"x", "y"})) || list.Equal(NewListLiteral([]string{"x", "z"})) || list.Equal(ListLiteral{}) || list.End() != child.End() {
		t.Fatalf("list = %v at %s..%s, %v", list, list.Start(), list.End(), err)
	}
	literal, err := list.First()
	if err != nil || !literal.Equal(NewLiteral("x")) || literal.Equal(NewLiteral("y")) || literal.Start().Column <= list.Start().Column || literal.End().Column >= list.End().Column {
		t.Fatalf("literal = %v at %s..%s, %v", literal, literal.Start(), literal.End(), err)
	}
	if !parsed.Left().IsZero() || !child.Left().IsZero() || !child.Right().IsZero() {
		t.Fatal("unexpected logical children")
	}
	var zero Predicate
	if zero.Start() != (Position{}) || zero.End() != (Position{}) || zero.Equal(zero) || !zero.Left().IsZero() || !zero.Right().IsZero() || zero.Operator() != "" {
		t.Fatal("absent expression exposed a semantic node")
	}
}
