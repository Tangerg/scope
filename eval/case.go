package eval

import (
	"errors"
	"fmt"
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/Tangerg/scope/core/metadata"
)

// CaseID identifies a case within a [Dataset].
type CaseID string

func (c CaseID) String() string { return string(c) }

func (c CaseID) Validate() error {
	value := c.String()
	if !utf8.ValidString(value) {
		return fmt.Errorf("%w: id must be valid UTF-8", ErrInvalidCase)
	}
	if value == "" || value != strings.TrimSpace(value) {
		return fmt.Errorf("%w: id must be non-empty without surrounding whitespace", ErrInvalidCase)
	}
	return nil
}

func validateFixtureID(fixtureID string) error {
	if !utf8.ValidString(fixtureID) {
		return errors.New("fixture identity must be valid UTF-8")
	}
	if fixtureID == "" || strings.TrimSpace(fixtureID) != fixtureID {
		return errors.New("fixture identity must be non-empty without surrounding whitespace")
	}
	return nil
}

// Case is one subject to evaluate. Copies of a case share what Subject refers
// to, so nothing may change it.
type Case[T any] struct {
	ID       CaseID
	Subject  T
	Metadata metadata.Map
}

func (c Case[T]) clone() Case[T] {
	c.Metadata = c.Metadata.Clone()
	return c
}

// Dataset is an ordered set of cases. FixtureID names its content: choose a new
// one when an input, a reference, or the selection of cases changes, but not
// for new outputs.
type Dataset[T any] struct {
	fixtureID string
	cases     []Case[T]
}

// NewDataset copies the cases and their metadata.
func NewDataset[T any](fixtureID string, cases ...Case[T]) (Dataset[T], error) {
	if err := validateFixtureID(fixtureID); err != nil {
		return Dataset[T]{}, fmt.Errorf("%w: %w", ErrInvalidDataset, err)
	}
	owned := slices.Clone(cases)
	seen := make(map[CaseID]struct{}, len(owned))
	for index, caseValue := range owned {
		if err := caseValue.ID.Validate(); err != nil {
			return Dataset[T]{}, fmt.Errorf("%w: cases[%d]: %w", ErrInvalidDataset, index, err)
		}
		if _, exists := seen[caseValue.ID]; exists {
			return Dataset[T]{}, fmt.Errorf("%w: duplicate id %q", ErrInvalidDataset, caseValue.ID)
		}
		seen[caseValue.ID] = struct{}{}
		owned[index] = caseValue.clone()
	}
	return Dataset[T]{fixtureID: fixtureID, cases: owned}, nil
}

func (d Dataset[T]) FixtureID() string { return d.fixtureID }

func (d Dataset[T]) Len() int { return len(d.cases) }

// Cases returns copies of the cases in their order.
func (d Dataset[T]) Cases() []Case[T] {
	cases := slices.Clone(d.cases)
	for index := range cases {
		cases[index] = cases[index].clone()
	}
	return cases
}
