package filter

import (
	"encoding/json"
	"fmt"
	"strconv"

	"github.com/Tangerg/scope/core/metadata"
)

// Match reports whether a document's metadata facts satisfy a predicate.
// An absent predicate admits every document; whether a filter is required is
// the caller's own rule.
// Numbers are compared exactly without conversion through float64. Invalid
// predicates, undecodable facts and type mismatches return errors rather than
// silently omitting matching documents.
func Match(expr Predicate, facts metadata.Map) (bool, error) {
	if expr.IsZero() {
		return true, nil
	}
	if err := expr.Validate(); err != nil {
		return false, err
	}
	e := evaluation{facts: facts, decoded: make(map[string]any)}
	return e.match(expr)
}

// Decode only fields reached by short-circuit evaluation. Repeated selectors
// over the same object share one exact JSON tree for this match.
type evaluation struct {
	facts   metadata.Map
	decoded map[string]any
}

func (e evaluation) match(predicate Predicate) (bool, error) {
	switch predicate.operator {
	case OpNot:
		matched, err := e.match(predicate.right)
		if err != nil {
			return false, err
		}
		return !matched, nil
	case OpAnd:
		left, err := e.match(predicate.left)
		if err != nil || !left {
			return false, err
		}
		return e.match(predicate.right)
	case OpOr:
		left, err := e.match(predicate.left)
		if err != nil || left {
			return left, err
		}
		return e.match(predicate.right)
	default:
		path := predicate.field.selector.path
		key := path[0].key
		value, ok := e.decoded[key]
		if !ok {
			var err error
			value, err = e.facts.Value(key)
			if err != nil {
				return false, fmt.Errorf("filter: decode metadata: %w", err)
			}
			e.decoded[key] = value
		}
		return matchField(predicate, lookupPath(value, path[1:]))
	}
}

// A missing key, an out-of-bounds index, or a segment applied to the wrong
// kind of container resolves to null, as it does in provider translations.
func lookupPath(current any, path []PathSegment) any {
	for _, segment := range path {
		switch container := current.(type) {
		case map[string]any:
			key, ok := segment.Key()
			if !ok {
				return nil
			}
			current = container[key]
		case []any:
			index, ok := segment.Index()
			if !ok || index >= uint64(len(container)) {
				return nil
			}
			current = container[index]
		default:
			return nil
		}
	}
	return current
}

func matchField(test Predicate, value any) (bool, error) {
	switch test.operator {
	case OpIs:
		return value == nil, nil
	case OpEqual, OpNotEqual:
		equal := matchesLiteral(value, test.field.literal)
		if test.operator == OpNotEqual {
			return !equal, nil
		}
		return equal, nil
	case OpIn:
		for _, literal := range test.field.list.values {
			if matchesLiteral(value, literal) {
				return true, nil
			}
		}
		return false, nil
	case OpHas:
		elements, _ := value.([]any)
		wanted := test.field.literal
		for _, element := range elements {
			if matchesLiteral(element, wanted) {
				return true, nil
			}
		}
		return false, nil
	case OpLike:
		if value == nil {
			return false, nil
		}
		text, ok := value.(string)
		if !ok {
			return false, fmt.Errorf("filter: evaluate pattern: LIKE left operand must be string, got %T", value)
		}
		return likeMatch(text, test.field.literal.text), nil
	case OpLess, OpLessEqual, OpGreater, OpGreaterEqual:
		if value == nil {
			return false, nil
		}
		number, ok := value.(json.Number)
		if !ok {
			return false, fmt.Errorf("filter: evaluate ordering expression: %s left operand must be numeric, got %T", test.operator, value)
		}
		order := compareDecimals(number.String(), test.field.literal.text)
		switch test.operator {
		case OpLess:
			return order < 0, nil
		case OpLessEqual:
			return order <= 0, nil
		case OpGreater:
			return order > 0, nil
		case OpGreaterEqual:
			return order >= 0, nil
		}
	}
	return false, fmt.Errorf("filter: unsupported field operator %s", test.operator)
}

func matchesLiteral(value any, literal Literal) bool {
	switch typed := value.(type) {
	case json.Number:
		return literal.IsNumber() && compareDecimals(typed.String(), literal.text) == 0
	case string:
		return literal.IsString() && typed == literal.text
	case bool:
		return literal.IsBool() && strconv.FormatBool(typed) == literal.text
	default:
		return false
	}
}

func likeMatch(value, pattern string) bool {
	s, p := []rune(value), []rune(pattern)
	si, pi := 0, 0
	starS, starP := -1, -1
	for si < len(s) {
		switch {
		case pi < len(p) && p[pi] == '%':
			starP = pi
			starS = si
			pi++
		case pi < len(p) && (p[pi] == '_' || p[pi] == s[si]):
			si++
			pi++
		case starP != -1:
			pi = starP + 1
			starS++
			si = starS
		default:
			return false
		}
	}
	for pi < len(p) && p[pi] == '%' {
		pi++
	}
	return pi == len(p)
}
