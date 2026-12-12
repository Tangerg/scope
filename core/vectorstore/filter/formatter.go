package filter

import "strings"

type formatter struct {
	output strings.Builder
}

func formatPredicate(predicate Predicate) string {
	if err := validatePredicate(predicate); err != nil {
		return ""
	}
	return formatValidated(predicate)
}

func formatValidated(predicate Predicate) string {
	var f formatter
	f.expression(predicate, formatRoot, false)
	return f.output.String()
}

type formatPrecedence uint8

const (
	formatRoot formatPrecedence = iota
	formatOr
	formatAnd
	formatTest
)

func (f *formatter) expression(expr Expr, parent formatPrecedence, right bool) {
	switch node := expr.(type) {
	case *Ident:
		f.output.WriteString(node.name)
	case *Literal:
		f.literal(node)
	case *ListLiteral:
		f.output.WriteByte('(')
		for i, value := range node.values {
			if i > 0 {
				f.output.WriteString(", ")
			}
			f.literal(value)
		}
		f.output.WriteByte(')')
	case *IndexExpr:
		f.expression(node.left, formatTest, false)
		f.output.WriteByte('[')
		f.literal(node.index)
		f.output.WriteByte(']')
	case *UnaryExpr:
		f.output.WriteString(node.operator.String())
		f.output.WriteString(" (")
		f.expression(node.right, formatRoot, false)
		f.output.WriteByte(')')
	case *BinaryExpr:
		f.binary(node, parent, right)
	default:
		panic("filter: formatter received an unvalidated expression")
	}
}

func (f *formatter) binary(binary *BinaryExpr, parent formatPrecedence, right bool) {
	// Reusing the very same operand on both sides is idempotent. Expanding
	// every occurrence could double the rendered size at each level.
	if binary.operator.IsLogicalOperator() && binary.left == binary.right {
		f.expression(binary.left, parent, right)
		return
	}
	precedence := f.precedence(binary)
	wrapped := precedence < parent || right && precedence == parent && precedence != formatTest
	if wrapped {
		f.output.WriteByte('(')
	}
	f.expression(binary.left, precedence, false)
	f.output.WriteByte(' ')
	f.output.WriteString(binary.operator.String())
	f.output.WriteByte(' ')
	f.expression(binary.right, precedence, true)
	if wrapped {
		f.output.WriteByte(')')
	}
}

func (f *formatter) precedence(binary *BinaryExpr) formatPrecedence {
	switch binary.operator {
	case OpOr:
		return formatOr
	case OpAnd:
		return formatAnd
	default:
		return formatTest
	}
}

var filterStringEscaper = strings.NewReplacer(
	`\`, `\\`,
	`'`, `\'`,
	"\n", `\n`,
	"\t", `\t`,
	"\r", `\r`,
)

func (f *formatter) literal(literal *Literal) {
	if literal.IsString() {
		f.output.WriteByte('\'')
		f.output.WriteString(filterStringEscaper.Replace(literal.text))
		f.output.WriteByte('\'')
		return
	}
	f.output.WriteString(literal.text)
}
