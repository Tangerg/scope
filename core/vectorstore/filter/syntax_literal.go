package filter

import (
	"fmt"
	"math"
	"reflect"
	"strconv"
	"strings"
	"unicode/utf8"
)

type Number interface {
	~int | ~int8 | ~int16 | ~int32 | ~int64 |
		~uint | ~uint8 | ~uint16 | ~uint32 | ~uint64 |
		~float32 | ~float64
}

type LiteralValue interface {
	Number | string | bool | Literal
}

func NewLiteral[T LiteralValue](value T) Literal {
	switch v := any(value).(type) {
	case Literal:
		return v
	case string:
		if !utf8.ValidString(v) {
			return Literal{invalid: fmt.Errorf("filter: invalid UTF-8 in string literal")}
		}
		return Literal{kind: LiteralString, text: v}
	case bool:
		return Literal{kind: LiteralBool, text: strconv.FormatBool(v)}
	}

	// Number also admits defined types, so use their underlying numeric kind.
	n := reflect.ValueOf(value)
	var text string
	switch n.Kind() {
	case reflect.Int, reflect.Int8, reflect.Int16, reflect.Int32, reflect.Int64:
		text = strconv.FormatInt(n.Int(), 10)
	case reflect.Uint, reflect.Uint8, reflect.Uint16, reflect.Uint32, reflect.Uint64:
		text = strconv.FormatUint(n.Uint(), 10)
	case reflect.Float32, reflect.Float64:
		f := n.Float()
		if math.IsNaN(f) || math.IsInf(f, 0) {
			return Literal{invalid: fmt.Errorf("filter: invalid number literal %v", f)}
		}
		text = canonicalFloat(f, n.Type().Bits())
	}
	return Literal{kind: LiteralNumber, text: text}
}

func canonicalFloat(number float64, bits int) string {
	if number == 0 {
		return "0"
	}
	return strconv.FormatFloat(number, 'g', -1, bits)
}

func NewListLiteral[T LiteralValue](values []T) ListLiteral {
	literals := make([]Literal, len(values))
	for i, value := range values {
		literals[i] = NewLiteral(value)
	}
	return newList(literals, Position{}, Position{})
}

func canonicalNumber(literal string) (string, error) {
	if !strings.ContainsAny(literal, ".eE") {
		if strings.HasPrefix(literal, "-") {
			number, err := strconv.ParseInt(literal, 10, 64)
			if err != nil {
				return "", fmt.Errorf("invalid integer %q", literal)
			}
			return strconv.FormatInt(number, 10), nil
		}
		number, err := strconv.ParseUint(literal, 10, 64)
		if err != nil {
			return "", fmt.Errorf("invalid integer %q", literal)
		}
		return strconv.FormatUint(number, 10), nil
	}

	number, err := strconv.ParseFloat(literal, 64)
	if err != nil || math.IsNaN(number) || math.IsInf(number, 0) {
		return "", fmt.Errorf("invalid number %q", literal)
	}
	return canonicalFloat(number, 64), nil
}
