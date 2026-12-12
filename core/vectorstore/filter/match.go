package filter

import (
	"encoding/json"
	"fmt"
	"strconv"

	"github.com/Tangerg/scope/core/metadata"
)

// Match reports whether a document's metadata facts satisfy a predicate.
// An absent predicate admits every document; whether a filter is required is
// the caller's own rule. A typed nil expression is not absent but invalid.
// Numbers are compared exactly without conversion through float64. Invalid
// predicates, undecodable facts and type mismatches return errors rather than
// silently omitting matching documents.
func Match(expr Predicate, facts metadata.Map) (bool, error) {
	if expr == nil {
		return true, nil
	}
	values, err := facts.Values()
	if err != nil {
		return false, fmt.Errorf("filter: decode metadata: %w", err)
	}
	if err := validatePredicate(expr); err != nil {
		return false, err
	}
	return make(predicateMatches).match(expr, values)
}

// Results belong to one document. A shared predicate can otherwise be
// evaluated exponentially many times even on a small, validated graph.
type predicateMatches map[Predicate]bool

func (p predicateMatches) match(predicate Predicate, values map[string]any) (bool, error) {
	if result, found := p[predicate]; found {
		return result, nil
	}
	result, err := p.evaluate(predicate, values)
	if err == nil {
		p[predicate] = result
	}
	return result, err
}

func (p predicateMatches) evaluate(predicate Predicate, values map[string]any) (bool, error) {
	if negation, ok := predicate.(*UnaryExpr); ok {
		matched, err := p.match(negation.right, values)
		if err != nil {
			return false, err
		}
		return !matched, nil
	}
	binary := predicate.(*BinaryExpr)
	if binary.operator.IsLogicalOperator() {
		left, err := p.match(binary.left.(Predicate), values)
		if err != nil {
			return false, err
		}
		if (binary.operator == OpAnd && !left) || (binary.operator == OpOr && left) {
			return left, nil
		}
		return p.match(binary.right.(Predicate), values)
	}
	path, err := binary.Path()
	if err != nil {
		return false, err
	}
	return matchField(binary, lookupPath(values, path))
}

// A missing key, an out-of-bounds index, or a segment applied to the wrong
// kind of container resolves to null, as it does in provider translations.
func lookupPath(values map[string]any, path []PathSegment) any {
	var current any = values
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

func matchField(binary *BinaryExpr, value any) (bool, error) {
	switch binary.operator {
	case OpIs:
		return value == nil, nil
	case OpEqual, OpNotEqual:
		equal := matchesLiteral(value, binary.right.(*Literal))
		if binary.operator == OpNotEqual {
			return !equal, nil
		}
		return equal, nil
	case OpIn:
		for _, literal := range binary.right.(*ListLiteral).values {
			if matchesLiteral(value, literal) {
				return true, nil
			}
		}
		return false, nil
	case OpHas:
		elements, _ := value.([]any)
		wanted := binary.right.(*Literal)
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
		return likeMatch(text, binary.right.(*Literal).text), nil
	case OpLess, OpLessEqual, OpGreater, OpGreaterEqual:
		if value == nil {
			return false, nil
		}
		number, ok := value.(json.Number)
		if !ok {
			return false, fmt.Errorf("filter: evaluate ordering expression: %s left operand must be numeric, got %T", binary.operator, value)
		}
		order := compareDecimals(number.String(), binary.right.(*Literal).text)
		switch binary.operator {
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
	return false, fmt.Errorf("filter: unsupported field operator %s", binary.operator)
}

func matchesLiteral(value any, literal *Literal) bool {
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
