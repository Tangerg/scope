package keyword

import (
	"github.com/Tangerg/scope/core/vectorstore"
	"github.com/Tangerg/scope/core/vectorstore/filter"
)

// EqualString returns the term of a predicate that compares a top-level key
// with a string for equality. Any other valid predicate is
// [vectorstore.ErrUnsupportedFilter].
func EqualString(p filter.Predicate) (string, error) {
	if err := p.Validate(); err != nil {
		return "", err
	}
	if p.Operator() != filter.OpEqual {
		return "", vectorstore.ErrUnsupportedFilter
	}
	condition, ok, err := Lower(p)
	if err != nil {
		return "", err
	}
	if !ok {
		return "", vectorstore.ErrUnsupportedFilter
	}
	return condition.Term, nil
}

// Condition is true of a document whose terms contain Term or, if Negated, do
// not contain it.
type Condition struct {
	Term    string
	Negated bool
}

// Lower returns the condition that is equivalent to a comparison of a top-level
// key: = or != with a string, or IS NULL. It reports false for any other
// predicate.
func Lower(b filter.Predicate) (Condition, bool, error) {
	path, err := b.Path()
	if err != nil || len(path) != 1 {
		return Condition{}, false, nil
	}
	key, ok := path[0].Key()
	if !ok {
		return Condition{}, false, nil
	}
	switch b.Operator() {
	case filter.OpIs:
		return Condition{Term: Presence(key), Negated: true}, true, nil
	case filter.OpEqual, filter.OpNotEqual:
		v, err := b.Value()
		if err != nil {
			return Condition{}, false, err
		}
		str, ok := v.(string)
		if !ok {
			return Condition{}, false, nil
		}
		return Condition{Term: String(key, str), Negated: b.Operator() == filter.OpNotEqual}, true, nil
	default:
		return Condition{}, false, nil
	}
}
