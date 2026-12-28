package filter

import (
	"fmt"
	"strings"
)

type Operator string

const (
	OpEqual        Operator = "=="
	OpNotEqual     Operator = "!="
	OpLess         Operator = "<"
	OpLessEqual    Operator = "<="
	OpGreater      Operator = ">"
	OpGreaterEqual Operator = ">="
	OpAnd          Operator = "and"
	OpOr           Operator = "or"
	OpNot          Operator = "not"
	OpIn           Operator = "in"
	OpHas          Operator = "has"

	// OpLike matches the whole string and is case-sensitive. The pattern %
	// stands for any run of characters, and _ for exactly one.
	OpLike Operator = "like"

	OpIs Operator = "is"
)

func (o Operator) String() string { return string(o) }

var operatorNames = map[Operator]string{
	OpEqual:        "EQ",
	OpNotEqual:     "NE",
	OpLess:         "LT",
	OpLessEqual:    "LE",
	OpGreater:      "GT",
	OpGreaterEqual: "GE",
}

func (o Operator) Name() string {
	if name, ok := operatorNames[o]; ok {
		return name
	}
	if o.IsBinary() || o.IsUnary() {
		return strings.ToUpper(string(o))
	}
	return "INVALID"
}

func (o Operator) IsEquality() bool { return o == OpEqual || o == OpNotEqual }

func (o Operator) IsOrdering() bool {
	return o == OpLess || o == OpLessEqual || o == OpGreater || o == OpGreaterEqual
}

func (o Operator) IsComparison() bool {
	return o.IsEquality() || o.IsOrdering()
}

func (o Operator) IsLogical() bool { return o == OpAnd || o == OpOr }

func (o Operator) IsMembership() bool {
	return o == OpIn || o == OpHas
}

func (o Operator) IsMatching() bool { return o.IsMembership() || o == OpLike }
func (o Operator) IsNull() bool     { return o == OpIs }

func (o Operator) IsBinary() bool {
	return o.IsComparison() || o.IsLogical() || o.IsMatching() || o.IsNull()
}

func (o Operator) IsUnary() bool { return o == OpNot }

// LogicalString returns a logical operator in upper case.
func (o Operator) LogicalString() (string, error) {
	if !o.IsLogical() {
		return "", fmt.Errorf("filter: format logical operator: expected logical operator, got %s", o.Name())
	}
	return o.Name(), nil
}

func (o Operator) inverseComparison() (Operator, error) {
	switch o {
	case OpEqual:
		return OpNotEqual, nil
	case OpNotEqual:
		return OpEqual, nil
	case OpLess:
		return OpGreaterEqual, nil
	case OpLessEqual:
		return OpGreater, nil
	case OpGreater:
		return OpLessEqual, nil
	case OpGreaterEqual:
		return OpLess, nil
	default:
		return "", fmt.Errorf("filter: invert operator: %s has no direct inverse", o.Name())
	}
}
