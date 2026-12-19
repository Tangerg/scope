package filter

import (
	"strconv"
	"strings"
)

type formatter struct {
	output strings.Builder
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
)

func (f *formatter) expression(node Predicate, parent formatPrecedence, right bool) {
	if node.field != nil {
		f.selector(node.field.selector)
		f.operator(node.operator)
		if node.operator == OpIn {
			f.output.WriteByte('(')
			for i, value := range node.field.list.values {
				if i > 0 {
					f.output.WriteString(", ")
				}
				f.literal(value)
			}
			f.output.WriteByte(')')
		} else {
			f.literal(node.field.literal)
		}
		return
	}
	if node.operator == OpNot {
		f.output.WriteString(node.operator.String())
		if node.right.operator == OpNot {
			f.output.WriteByte(' ')
			f.expression(node.right, formatRoot, false)
			return
		}
		f.output.WriteString(" (")
		f.expression(node.right, formatRoot, false)
		f.output.WriteByte(')')
		return
	}
	precedence := f.precedence(node)
	wrapped := precedence < parent || right && precedence == parent
	if wrapped {
		f.output.WriteByte('(')
	}
	f.expression(node.left, precedence, false)
	f.operator(node.operator)
	f.expression(node.right, precedence, true)
	if wrapped {
		f.output.WriteByte(')')
	}
}

func (f *formatter) operator(op Operator) {
	f.output.WriteByte(' ')
	f.output.WriteString(op.String())
	f.output.WriteByte(' ')
}

func (f *formatter) selector(s Selector) {
	f.output.WriteString(s.path[0].key)
	for _, segment := range s.path[1:] {
		f.output.WriteByte('[')
		if index, ok := segment.Index(); ok {
			f.output.WriteString(strconv.FormatUint(index, 10))
		} else {
			f.quoted(segment.key)
		}
		f.output.WriteByte(']')
	}
}

func (f *formatter) precedence(binary Predicate) formatPrecedence {
	switch binary.operator {
	case OpOr:
		return formatOr
	default:
		return formatAnd
	}
}

var filterStringEscaper = strings.NewReplacer(
	`\`, `\\`,
	`'`, `\'`,
	"\n", `\n`,
	"\t", `\t`,
	"\r", `\r`,
)

func (f *formatter) literal(literal Literal) {
	if literal.IsString() {
		f.quoted(literal.text)
		return
	}
	f.output.WriteString(literal.text)
}

func (f *formatter) quoted(text string) {
	f.output.WriteByte('\'')
	f.output.WriteString(filterStringEscaper.Replace(text))
	f.output.WriteByte('\'')
}
