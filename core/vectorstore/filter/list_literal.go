package filter

import (
	"errors"
	"fmt"
	"slices"
	"strconv"
)

// ListLiteral is an immutable homogeneous list used by IN expressions.
type ListLiteral struct {
	values  []Literal
	start   Position
	end     Position
	invalid error
}

func (l ListLiteral) Len() int {
	return len(l.values)
}

func (l ListLiteral) Literals() []Literal {
	return slices.Clone(l.values)
}

func (l ListLiteral) First() (Literal, error) {
	if err := l.validate(); err != nil {
		return Literal{}, err
	}
	return l.values[0], nil
}

func (l ListLiteral) Start() Position {
	return l.start
}

func (l ListLiteral) End() Position {
	return l.end
}

func (l ListLiteral) Equal(o ListLiteral) bool {
	if len(l.values) == 0 || len(l.values) != len(o.values) {
		return false
	}
	for i := range l.values {
		if !l.values[i].Equal(o.values[i]) {
			return false
		}
	}
	return true
}

func (l ListLiteral) Values() (any, error) {
	if err := l.validate(); err != nil {
		return nil, err
	}
	switch l.values[0].kind {
	case LiteralString:
		out := make([]string, len(l.values))
		for i, v := range l.values {
			out[i] = v.text
		}
		return out, nil
	case LiteralBool:
		out := make([]bool, len(l.values))
		for i, v := range l.values {
			out[i] = v.text == "true"
		}
		return out, nil
	default:
		return l.numberValues()
	}
}

func (l ListLiteral) numberValues() (any, error) {
	form := signedInteger
	for _, literal := range l.values {
		form = max(form, literal.numberForm())
		if form == decimalNumber {
			break
		}
	}
	switch form {
	case decimalNumber:
		out := make([]float64, len(l.values))
		for i, v := range l.values {
			value, err := v.AsFloat64()
			if err != nil {
				return nil, fmt.Errorf("filter: decimal list element %d: %w", i, err)
			}
			out[i] = value
		}
		return out, nil
	case unsignedInteger:
		out := make([]uint64, len(l.values))
		for i, v := range l.values {
			if v.text[0] == '-' {
				return nil, errors.New("filter: numeric list spans signed and unsigned integer ranges")
			}
			value, err := strconv.ParseUint(v.text, 10, 64)
			if err != nil {
				return nil, err
			}
			out[i] = value
		}
		return out, nil
	default:
		out := make([]int64, len(l.values))
		for i, v := range l.values {
			value, err := strconv.ParseInt(v.text, 10, 64)
			if err != nil {
				return nil, err
			}
			out[i] = value
		}
		return out, nil
	}
}

// newList takes ownership of values. Parsing and typed construction are
// the only writes to a list. Consumers can rely on its element kind.
func newList(values []Literal, start, end Position) ListLiteral {
	for i, value := range values {
		if err := value.validate(); err != nil {
			return ListLiteral{invalid: err}
		}
		if value.IsNull() {
			return ListLiteral{invalid: fmt.Errorf("filter: list elements cannot be NULL at %s", value.Start())}
		}
		if !value.IsSameKind(values[0]) {
			return ListLiteral{invalid: fmt.Errorf("filter: list element %d has kind %s, expected %s at %s", i, value.kind, values[0].kind, value.Start())}
		}
	}
	return ListLiteral{values: values, start: start, end: end}
}

func (l ListLiteral) validate() error {
	if l.invalid != nil {
		return l.invalid
	}
	if len(l.values) == 0 {
		return fmt.Errorf("filter: list literal cannot be empty at %s", l.Start())
	}
	return nil
}
