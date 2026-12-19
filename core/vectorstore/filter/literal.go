package filter

import (
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"math/big"
	"strconv"
	"strings"
)

type LiteralKind string

const (
	LiteralString LiteralKind = "string"
	LiteralNumber LiteralKind = "number"
	LiteralBool   LiteralKind = "bool"
	LiteralNull   LiteralKind = "null"
)

// Literal is an immutable scalar constant. Text is the canonical semantic
// representation; typed methods reject mismatched kinds.
type Literal struct {
	kind    LiteralKind
	text    string
	start   Position
	end     Position
	invalid error
}

func (l Literal) Kind() LiteralKind {
	return l.kind
}

func (l Literal) Text() string {
	return l.text
}

func (l Literal) Start() Position {
	return l.start
}

func (l Literal) End() Position {
	return l.end
}

func (l Literal) Equal(o Literal) bool {
	return l.kind != "" && l.kind == o.kind && l.text == o.text
}

func (l Literal) IsString() bool { return l.kind == LiteralString }
func (l Literal) IsNumber() bool { return l.kind == LiteralNumber }
func (l Literal) IsBool() bool   { return l.kind == LiteralBool }
func (l Literal) IsNull() bool   { return l.kind == LiteralNull }

func (l Literal) IsSameKind(other Literal) bool {
	return l.kind != "" && l.kind == other.kind
}

func (l Literal) AsString() (string, error) {
	if !l.IsString() {
		return "", fmt.Errorf("filter: read string literal: expected string, got %s", l.kind)
	}
	return l.text, nil
}

func (l Literal) AsNumber() (json.Number, error) {
	if !l.IsNumber() {
		return "", fmt.Errorf("filter: read number literal: expected number, got %s", l.kind)
	}
	return json.Number(l.text), nil
}

func (l Literal) AsBool() (bool, error) {
	if !l.IsBool() {
		return false, fmt.Errorf("filter: read boolean literal: expected bool, got %s", l.kind)
	}
	return l.text == "true", nil
}

// NumberText renders a plain decimal numeral for provider grammars that do not
// accept exponent notation. Integral literals keep their exact digits; decimal
// and exponent literals preserve the float64 selected during construction.
// Text returns the canonical form, which may use an exponent.
func (l Literal) NumberText() (string, error) {
	if !l.IsNumber() {
		return "", fmt.Errorf("filter: expected number, got %s", l.kind)
	}
	if l.numberForm() != decimalNumber {
		return l.text, nil
	}
	number, err := strconv.ParseFloat(l.text, 64)
	if err != nil {
		return "", fmt.Errorf("filter: render number literal: invalid number %q: %w", l.text, err)
	}
	return strconv.FormatFloat(number, 'f', -1, 64), nil
}

func (l Literal) IsInteger() (bool, error) {
	number, err := l.numberRat()
	if err != nil {
		return false, err
	}
	return number.IsInt(), nil
}

// AsInt64 converts an integral number literal without rounding.
func (l Literal) AsInt64() (int64, error) {
	if l.IsNumber() && l.numberForm() != decimalNumber {
		return strconv.ParseInt(l.text, 10, 64)
	}
	number, err := l.numberRat()
	if err != nil {
		return 0, err
	}
	if !number.IsInt() {
		return 0, fmt.Errorf("filter: convert literal to int64: number %q is not an integer", l.text)
	}
	integer := number.Num()
	if !integer.IsInt64() {
		return 0, fmt.Errorf("filter: convert literal to int64: integer %q exceeds int64", l.text)
	}
	return integer.Int64(), nil
}

// AsInt converts an integral number literal without rounding and rejects values
// outside the platform int range.
func (l Literal) AsInt() (int, error) {
	value, err := l.AsInt64()
	if err != nil {
		return 0, err
	}
	converted := int(value)
	if int64(converted) != value {
		return 0, fmt.Errorf("filter: convert literal to int: integer %q exceeds int", l.text)
	}
	return converted, nil
}

// AsFloat64 preserves the float64 already selected for decimal and exponent
// literals. Integer literals must be exactly representable in a double.
func (l Literal) AsFloat64() (float64, error) {
	if !l.IsNumber() {
		return 0, fmt.Errorf("filter: expected number, got %s", l.kind)
	}
	if l.numberForm() == decimalNumber {
		return strconv.ParseFloat(l.text, 64)
	}
	number, err := l.numberRat()
	if err != nil {
		return 0, err
	}
	value, exact := number.Float64()
	if !exact {
		return 0, fmt.Errorf("filter: convert literal to float64: integer %q loses precision", l.text)
	}
	return value, nil
}

// AsFloat32 converts a number for provider APIs that accept a float. It rejects
// overflow and integral values that would be rounded.
func (l Literal) AsFloat32() (float32, error) {
	value, err := l.AsFloat64()
	if err != nil {
		return 0, fmt.Errorf("filter: convert literal to float32: %w", err)
	}
	converted := float32(value)
	if math.IsInf(float64(converted), 0) {
		return 0, fmt.Errorf("filter: convert literal to float32: number %q exceeds float32", l.text)
	}
	if math.Trunc(value) == value && float64(converted) != value {
		return 0, fmt.Errorf("filter: convert literal to float32: integer %q loses precision", l.text)
	}
	return converted, nil
}

func (l Literal) pathSegment() (PathSegment, error) {
	switch {
	case l.IsString():
		key, err := l.AsString()
		if err != nil {
			return PathSegment{}, err
		}
		return PathSegment{key: key}, nil
	case l.IsNumber():
		index, ok := l.integerIndex()
		if !ok {
			return PathSegment{}, fmt.Errorf("filter: numeric index must be a non-negative integer in the int64 range, got %q at %s", l.text, l.Start())
		}
		return PathSegment{index: index, isIndex: true}, nil
	default:
		return PathSegment{}, fmt.Errorf("filter: index must be a string or number, got %s at %s", l.Kind(), l.Start())
	}
}

// Value decodes the literal into a Go scalar. Decimal and exponent literals
// use the float64 representation selected during literal construction.
func (l Literal) Value() (any, error) {
	if err := l.validate(); err != nil {
		return nil, err
	}
	switch {
	case l.IsString():
		return l.AsString()
	case l.IsNumber():
		return l.decodeNumber()
	case l.IsBool():
		return l.AsBool()
	default:
		return nil, fmt.Errorf("filter: decode literal value: unsupported kind %s", l.kind)
	}
}

type numberForm uint8

const (
	signedInteger numberForm = iota
	unsignedInteger
	decimalNumber
)

var largestSignedInteger = strconv.FormatInt(math.MaxInt64, 10)

// Canonical integers have no leading zeros. Classify by magnitude before
// conversion so a numeric list can allocate its final slice directly.
func (l Literal) numberForm() numberForm {
	if strings.ContainsAny(l.text, ".eE") {
		return decimalNumber
	}
	if l.text[0] != '-' && (len(l.text) > len(largestSignedInteger) || len(l.text) == len(largestSignedInteger) && l.text > largestSignedInteger) {
		return unsignedInteger
	}
	return signedInteger
}

func (l Literal) decodeNumber() (any, error) {
	switch l.numberForm() {
	case decimalNumber:
		return strconv.ParseFloat(l.text, 64)
	case unsignedInteger:
		return strconv.ParseUint(l.text, 10, 64)
	default:
		return strconv.ParseInt(l.text, 10, 64)
	}
}

func (l Literal) numberRat() (*big.Rat, error) {
	if !l.IsNumber() {
		return nil, fmt.Errorf("filter: expected number literal, got %v", l)
	}
	number, ok := new(big.Rat).SetString(l.text)
	if !ok {
		return nil, fmt.Errorf("filter: invalid number literal %q", l.text)
	}
	return number, nil
}

func (l Literal) integerIndex() (uint64, bool) {
	index, err := l.AsInt64()
	if err != nil || index < 0 {
		return 0, false
	}
	return uint64(index), true
}

func (l Literal) validate() error {
	if l.invalid != nil {
		return l.invalid
	}
	if l.kind == "" {
		return errors.New("filter: missing literal")
	}
	return nil
}
