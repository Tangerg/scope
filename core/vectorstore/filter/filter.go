package filter

import (
	"strings"
	"unicode/utf8"
)

// Parse validates and normalizes a portable filter expression.
func Parse(input string) (Predicate, error) {
	if !utf8.ValidString(input) {
		return Predicate{}, newSyntaxError(Position{Line: 1, Column: 1}, "", "expression contains invalid UTF-8")
	}
	if strings.TrimSpace(input) == "" {
		return Predicate{}, newSyntaxError(Position{Line: 1, Column: 1}, "", "expression is empty")
	}
	p := parser{scanner: newScanner(input)}
	if err := p.advance(); err != nil {
		return Predicate{}, err
	}
	expr, err := p.parse()
	if err != nil {
		return Predicate{}, err
	}
	if err := expr.Validate(); err != nil {
		return Predicate{}, err
	}
	return optimize(expr), nil
}
