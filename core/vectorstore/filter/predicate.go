package filter

import (
	"errors"
	"fmt"
)

var ErrMissingPredicate = errors.New("filter: predicate is required")

// Predicate is an immutable boolean expression. The zero value is the absence
// of a filter; Validate rejects it, as it does an invalid operand, even one
// that Match would not reach. A predicate has at most 1,024 levels and 65,535
// operations, where a shared operand counts at each use.
type Predicate struct{ *predicateNode }

type predicateNode struct {
	operator     Operator
	left, right  Predicate
	field        *fieldTest
	start, end   Position
	depth, nodes uint32
	err          error
}

type fieldTest struct {
	selector Selector
	literal  Literal
	list     *ListLiteral
}

const (
	maxPredicateDepth = 1024
	maxPredicateNodes = 65535
)

func (p Predicate) IsZero() bool { return p.predicateNode == nil }

func (p Predicate) Validate() error {
	if p.IsZero() {
		return ErrMissingPredicate
	}
	return p.err
}

func (p Predicate) Start() Position {
	if p.IsZero() {
		return Position{}
	}
	return p.start
}

func (p Predicate) End() Position {
	if p.IsZero() {
		return Position{}
	}
	return p.end
}

func (p Predicate) Operator() Operator {
	if p.IsZero() {
		return ""
	}
	return p.operator
}

// Left returns the first operand of AND or OR, and the zero Predicate
// otherwise.
func (p Predicate) Left() Predicate {
	if p.IsZero() {
		return Predicate{}
	}
	return p.left
}

// Right returns the last operand of AND, OR, or NOT, and the zero Predicate
// otherwise.
func (p Predicate) Right() Predicate {
	if p.IsZero() {
		return Predicate{}
	}
	return p.right
}

func invalidPredicate(err error) Predicate {
	return Predicate{&predicateNode{err: err}}
}

func junction(left Predicate, op Operator, right Predicate, start, end Position) Predicate {
	if err := left.Validate(); err != nil {
		return invalidPredicate(err)
	}
	if err := right.Validate(); err != nil {
		return invalidPredicate(err)
	}
	if left == right {
		return left
	}
	return compound(op, left, right, start, end)
}

func negation(right Predicate, start, end Position) Predicate {
	if err := right.Validate(); err != nil {
		return invalidPredicate(err)
	}
	return compound(OpNot, Predicate{}, right, start, end)
}

func compound(op Operator, left, right Predicate, start, end Position) Predicate {
	depth, nodes := right.depth+1, right.nodes+1
	if !left.IsZero() {
		depth = max(depth, left.depth+1)
		nodes += left.nodes
	}
	if depth > maxPredicateDepth {
		return invalidPredicate(fmt.Errorf("filter: predicate nests deeper than %d levels", maxPredicateDepth))
	}
	if nodes > maxPredicateNodes {
		return invalidPredicate(fmt.Errorf("filter: predicate expands to more than %d operations", maxPredicateNodes))
	}
	return Predicate{&predicateNode{operator: op, left: left, right: right, depth: depth, nodes: nodes, start: start, end: end}}
}

func fieldPredicate(op Operator, field *fieldTest, start, end Position) Predicate {
	return Predicate{&predicateNode{operator: op, field: field, depth: 1, nodes: 1, start: start, end: end}}
}

func membership(selector Selector, list ListLiteral, start, end Position) Predicate {
	if err := selector.validate(); err != nil {
		return invalidPredicate(err)
	}
	if err := list.validate(); err != nil {
		return invalidPredicate(err)
	}
	return fieldPredicate(OpIn, &fieldTest{selector: selector, list: &list}, start, end)
}

func comparison(selector Selector, op Operator, value Literal, start, end Position) Predicate {
	if err := selector.validate(); err != nil {
		return invalidPredicate(err)
	}
	if err := value.validate(); err != nil {
		return invalidPredicate(err)
	}
	switch {
	case op.IsOrderingOperator() && !value.IsNumber():
		return invalidPredicate(fmt.Errorf("filter: %s right operand must be numeric at %s", op.Name(), value.Start()))
	case op == OpLike && !value.IsString():
		return invalidPredicate(fmt.Errorf("filter: LIKE requires a string pattern at %s", value.Start()))
	case op != OpIs && value.IsNull():
		return invalidPredicate(fmt.Errorf("filter: %s cannot compare NULL at %s", op.Name(), value.Start()))
	}
	return fieldPredicate(op, &fieldTest{selector: selector, literal: value}, start, end)
}

func (p Predicate) String() string {
	if p.Validate() != nil {
		return ""
	}
	return formatValidated(p)
}

// JSONSchemaModel describes the textual form. JSON null is an absent filter.
func (Predicate) JSONSchemaModel() any { return new(string) }

func (p Predicate) MarshalText() ([]byte, error) {
	if err := p.Validate(); err != nil {
		return nil, err
	}
	return []byte(formatValidated(p)), nil
}

func (p *Predicate) UnmarshalText(text []byte) error {
	parsed, err := Parse(string(text))
	if err != nil {
		return err
	}
	*p = parsed
	return nil
}

func (p Predicate) Equal(q Predicate) bool {
	return p.Validate() == nil && q.Validate() == nil && equalPredicates(p, q)
}

func equalPredicates(p, q Predicate) bool {
	if p == q {
		return true
	}
	if p.operator != q.operator {
		return false
	}
	if p.field != nil {
		if !p.field.selector.Equal(q.field.selector) {
			return false
		}
		if p.operator == OpIn {
			return p.field.list.Equal(*q.field.list)
		}
		return p.field.literal.Equal(q.field.literal)
	}
	return (p.operator == OpNot || equalPredicates(p.left, q.left)) && equalPredicates(p.right, q.right)
}

func (p Predicate) Selector() (Selector, error) {
	if p.IsZero() || p.field == nil {
		return Selector{}, fmt.Errorf("filter: %s requires a selector at %s", p.Operator().Name(), p.Start())
	}
	return p.field.selector, nil
}

// Path returns the path that the field test selects. A key may be any UTF-8
// text: bind it as a value, or use [Predicate.IdentifierPath] before writing it
// into a query. A backend that cannot select an array element must reject an
// index.
func (p Predicate) Path() ([]PathSegment, error) {
	selector, err := p.Selector()
	if err != nil {
		return nil, err
	}
	return selector.Path()
}

// IdentifierPath returns the path for a filter language that cannot quote
// names. It rejects an index and any key outside [A-Za-z_][A-Za-z0-9_]*, which
// could otherwise inject query syntax.
func (p Predicate) IdentifierPath() ([]string, error) {
	selector, err := p.Selector()
	if err != nil {
		return nil, err
	}
	keys := make([]string, 0, len(selector.path))
	for _, segment := range selector.path {
		key, ok := segment.Key()
		if !ok {
			index, _ := segment.Index()
			return nil, fmt.Errorf(
				"filter: read identifier path: array index [%d] at %s cannot be named in this store's filter language",
				index, p.Start())
		}
		if !isPlainIdentifier(key) {
			return nil, fmt.Errorf(
				"filter: read identifier path: key %q at %s is not a plain identifier, so it cannot be named in this store's filter language",
				key, p.Start())
		}
		keys = append(keys, key)
	}
	return keys, nil
}

func isPlainIdentifier(key string) bool {
	if key == "" {
		return false
	}
	for index, character := range key {
		switch {
		case character >= 'a' && character <= 'z',
			character >= 'A' && character <= 'Z',
			character == '_':
		case character >= '0' && character <= '9':
			if index == 0 {
				return false
			}
		default:
			return false
		}
	}
	return true
}

func (p Predicate) Literal() (Literal, error) {
	if p.IsZero() || p.field == nil || p.operator == OpIn {
		return Literal{}, fmt.Errorf("filter: %s requires a literal at %s", p.Operator().Name(), p.Start())
	}
	return p.field.literal, nil
}

func (p Predicate) Value() (any, error) {
	literal, err := p.Literal()
	if err != nil {
		return nil, err
	}
	return literal.Value()
}

func (p Predicate) List() (ListLiteral, error) {
	if p.Operator() != OpIn {
		return ListLiteral{}, fmt.Errorf("filter: %s requires a list at %s", p.Operator().Name(), p.Start())
	}
	return *p.field.list, nil
}

func (p Predicate) Pattern() (string, error) {
	literal, err := p.Literal()
	if err != nil {
		return "", err
	}
	return literal.AsString()
}

// Inverse returns the comparison that holds exactly where p does not, also for
// a missing or null value.
func (p Predicate) Inverse() (Predicate, error) {
	if err := p.Validate(); err != nil {
		return Predicate{}, err
	}
	op, err := p.operator.inverseComparison()
	if err != nil {
		return Predicate{}, err
	}
	inverse := fieldPredicate(op, p.field, p.start, p.end)
	if p.operator.IsOrderingOperator() {
		null := comparison(p.field.selector, OpIs, Literal{kind: LiteralNull, text: string(LiteralNull)}, p.start, p.end)
		return Or(null, inverse), nil
	}
	return inverse, nil
}
