package filter

import (
	"strings"
	"unicode/utf8"
)

// Parse reads the textual form of a predicate:
//
//	Predicate = And { "or" And } .
//	And       = Not { "and" Not } .
//	Not       = "not" Not | "(" Predicate ")" | Test .
//	Test      = Selector ( "==" | "!=" | "<" | "<=" | ">" | ">=" ) Literal |
//	            Selector [ "not" ] "in" "(" Literal { "," Literal } ")" |
//	            Selector "has" Literal |
//	            Selector "like" string |
//	            Selector "is" [ "not" ] "null" .
//	Selector  = identifier { "[" ( string | number ) "]" } .
//	Literal   = string | number | "true" | "false" .
//
// An identifier is a letter followed by letters, digits, and underscores.
// Keywords ignore case and are not identifiers. A string is in single quotes
// and has the escapes \\, \', \", \n, \t, and \r. A number is written as in
// JSON; an integer must fit in an int64 or a uint64, and any other number
// becomes a float64.
//
// The operators <, <=, >, and >= take a number, and the literals of a list have
// one kind. A string in brackets is a key and a number is an index, so
// profile['name'] is a member of the field profile and tags[0] is the first
// element of tags.
//
// The result may be a simpler predicate with the same meaning.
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
