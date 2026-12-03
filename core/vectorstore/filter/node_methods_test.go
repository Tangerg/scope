package filter_test

import (
	"math"
	"strings"
	"testing"

	"github.com/Tangerg/scope/core/vectorstore/filter"
)

func mustParseBinary(t *testing.T, src string) *filter.BinaryExpr {
	t.Helper()
	expr, err := filter.Parse(src)
	if err != nil {
		t.Fatalf("filter.Parse(%q): %v", src, err)
	}
	be, ok := expr.(*filter.BinaryExpr)
	if !ok {
		t.Fatalf("expected *filter.BinaryExpr, got %T", expr)
	}
	return be
}

func TestOperatorLogicalString(t *testing.T) {
	if op, _ := filter.OpAnd.LogicalString(); op != "AND" {
		t.Fatalf("AND → %q, want AND", op)
	}
	if op, _ := filter.OpOr.LogicalString(); op != "OR" {
		t.Fatalf("OR → %q, want OR", op)
	}
	if _, err := filter.OpEqual.LogicalString(); err == nil {
		t.Fatal("non-logical kind must error")
	}
}

func TestBinaryExprListNonEmpty(t *testing.T) {
	e := mustParseBinary(t, `a in (1, 2, 3)`)
	list, err := e.List()
	if err != nil {
		t.Fatalf("BinaryExpr.List: %v", err)
	}
	if got := list.Len(); got != 3 {
		t.Fatalf("len = %d, want 3", got)
	}
}

func TestBinaryExprListRejectsNonList(t *testing.T) {
	e := mustParseBinary(t, `a == 1`)
	_, err := e.List()
	if err == nil || !strings.Contains(err.Error(), "list") {
		t.Fatalf("expected list error, got %v", err)
	}
}

func TestBinaryExprPattern(t *testing.T) {
	e := mustParseBinary(t, `a like '%foo%'`)
	got, err := e.Pattern()
	if err != nil {
		t.Fatalf("BinaryExpr.Pattern: %v", err)
	}
	if got != "%foo%" {
		t.Fatalf("got %q, want %%foo%%", got)
	}

	bad := filter.Like("a", filter.NewLiteral(42))
	if _, err := bad.Pattern(); err == nil {
		t.Fatal("non-string pattern must error")
	}
}

func TestListLiteralValuesStrings(t *testing.T) {
	e := mustParseBinary(t, `a in ('x', 'y', 'z')`)
	list, _ := e.List()

	slice, err := list.Values()
	if err != nil {
		t.Fatalf("ListLiteral.Values: %v", err)
	}
	xs, ok := slice.([]string)
	if !ok {
		t.Fatalf("slice type = %T, want []string", slice)
	}
	if len(xs) != 3 || xs[0] != "x" || xs[2] != "z" {
		t.Fatalf("xs = %v, want [x y z]", xs)
	}
}

func TestListLiteralValuesNumbers(t *testing.T) {
	e := mustParseBinary(t, `a in (1, 2, 3.5)`)
	list, _ := e.List()

	slice, err := list.Values()
	if err != nil {
		t.Fatalf("ListLiteral.Values: %v", err)
	}
	ns, ok := slice.([]float64)
	if !ok {
		t.Fatalf("slice type = %T, want []float64", slice)
	}
	if len(ns) != 3 || ns[2] != 3.5 {
		t.Fatalf("ns = %v, want [1 2 3.5]", ns)
	}
}

func TestListLiteralValuesIntegersStayExact(t *testing.T) {
	e := mustParseBinary(t, `a in (1, 2, 3)`)
	list, _ := e.List()

	slice, err := list.Values()
	if err != nil {
		t.Fatal(err)
	}
	values, ok := slice.([]int64)
	if !ok || len(values) != 3 || values[2] != 3 {
		t.Fatalf("slice = %#v (%T), want []int64{1, 2, 3}", slice, slice)
	}
}

func TestLiteralValuePreservesUint64(t *testing.T) {
	literal := filter.NewLiteral(uint64(math.MaxUint64))
	value, err := literal.Value()
	if err != nil {
		t.Fatal(err)
	}
	if value != uint64(math.MaxUint64) {
		t.Fatalf("value = %#v (%T), want MaxUint64", value, value)
	}
}

func TestSelectorPathIncludesBaseIdentifier(t *testing.T) {
	tests := []struct {
		name string
		expr filter.Selector
		want string
	}{
		{name: "bare", expr: filter.NewIdent("author"), want: "author"},
		{name: "nested", expr: filter.Index(filter.Index("profile", "name"), "first"), want: "profile/name/first"},
		{name: "numeric", expr: filter.Index("items", 2), want: "items/[2]"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := tt.expr.Path()
			if err != nil {
				t.Fatal(err)
			}
			if pathText(got) != tt.want {
				t.Fatalf("path = %s, want %s", pathText(got), tt.want)
			}
		})
	}
}

func TestBinaryOperandsExposeSemanticValues(t *testing.T) {
	expr := filter.EQ(filter.Index("profile", "name"), "scope")
	selector, err := expr.Selector()
	if err != nil {
		t.Fatal(err)
	}
	indexed, ok := selector.(*filter.IndexExpr)
	if !ok || indexed.Left() == nil || indexed.Index() == nil {
		t.Fatalf("selector = %#v, want populated IndexExpr", selector)
	}
	path, err := expr.Path()
	if err != nil || pathText(path) != "profile/name" {
		t.Fatalf("Path() = %s, %v", pathText(path), err)
	}
	value, err := expr.Value()
	if err != nil || value != "scope" {
		t.Fatalf("Value() = %#v, %v", value, err)
	}

	if _, err := (*filter.BinaryExpr)(nil).Selector(); err == nil {
		t.Fatal("nil BinaryExpr.Selector returned nil error")
	}
	if _, err := filter.And(filter.EQ("a", 1), filter.EQ("b", 2)).Selector(); err == nil {
		t.Fatal("logical BinaryExpr.Selector returned nil error")
	}
}

func TestListLiteralValuesBools(t *testing.T) {
	e := mustParseBinary(t, `a in (true, false, true)`)
	list, _ := e.List()

	slice, err := list.Values()
	if err != nil {
		t.Fatalf("ListLiteral.Values: %v", err)
	}
	bs, ok := slice.([]bool)
	if !ok {
		t.Fatalf("slice type = %T, want []bool", slice)
	}
	if len(bs) != 3 || bs[0] != true || bs[1] != false {
		t.Fatalf("bs = %v, want [true false true]", bs)
	}
}

func TestListValuesRejectMixedLiteralKinds(t *testing.T) {
	for name, values := range map[string][]*filter.Literal{
		"signed":   {filter.NewLiteral(1), filter.NewLiteral("two")},
		"unsigned": {filter.NewLiteral(uint64(1 << 63)), filter.NewLiteral(true)},
		"decimal":  {filter.NewLiteral(1.5), filter.NewLiteral("two")},
	} {
		t.Run(name, func(t *testing.T) {
			defer func() {
				if value := recover(); value != nil {
					t.Fatalf("Values panicked: %v", value)
				}
			}()
			if got, err := filter.NewListLiteral(values).Values(); err == nil || got != nil {
				t.Fatalf("Values() = %v, %v; want nil and error", got, err)
			}
		})
	}
}
