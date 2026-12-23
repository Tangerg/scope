package filter

import (
	"errors"
	"fmt"
	"slices"
	"unicode"
)

// Selector is an immutable path into metadata. Its first segment names a field.
type Selector struct {
	path       []PathSegment
	start, end Position
	err        error
}

func NewIdent(name string) Selector {
	if !validName(name) {
		return Selector{err: fmt.Errorf("filter: invalid identifier %q", name)}
	}
	return identifier(name, Position{}, Position{})
}

func identifier(name string, start, end Position) Selector {
	return Selector{path: []PathSegment{{key: name}}, start: start, end: end}
}

func validName(name string) bool {
	if name == "" || keywordKind(name) != tokenIdent {
		return false
	}
	for i, r := range name {
		if !identifierRune(r, i == 0) {
			return false
		}
	}
	return true
}

func identifierRune(r rune, first bool) bool {
	return unicode.IsLetter(r) || !first && (unicode.IsDigit(r) || r == '_')
}

func (s Selector) validate() error {
	if s.err != nil {
		return s.err
	}
	if len(s.path) == 0 {
		return errors.New("filter: missing selector")
	}
	return nil
}

// Path returns a copy.
func (s Selector) Path() ([]PathSegment, error) {
	if err := s.validate(); err != nil {
		return nil, err
	}
	return slices.Clone(s.path), nil
}

func (s Selector) Start() Position { return s.start }
func (s Selector) End() Position   { return s.end }

func (s Selector) Equal(o Selector) bool {
	return s.validate() == nil && slices.Equal(s.path, o.path)
}

type SelectorValue interface{ string | Selector }

func leftOperand[L SelectorValue](left L) Selector {
	if selector, ok := any(left).(Selector); ok {
		return selector
	}
	return NewIdent(any(left).(string))
}

// Index returns left extended by one segment. left itself does not change.
func Index[L SelectorValue, I Number | string | Literal](left L, index I) Selector {
	s := leftOperand(left)
	if err := s.validate(); err != nil {
		return Selector{err: err}
	}
	segment, err := NewLiteral(index).pathSegment()
	if err != nil {
		return Selector{err: err}
	}
	return Selector{path: append(slices.Clip(s.path), segment)}
}
