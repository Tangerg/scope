package planning

import (
	"fmt"
	"math"
	"slices"
	"strings"

	"github.com/Tangerg/scope/agent/run"
)

const defaultActionCost = 1

// CostFunc must be pure, deterministic, concurrency-safe, and bounded. A Planner
// cannot interrupt a callback that does not return. Invalid costs fail the search.
type CostFunc func(source WorldState) (float64, error)

// FixedCost defers validation until an Action evaluates the cost so fixed and
// dynamic costs share one error contract.
func FixedCost(value float64) CostFunc {
	return func(WorldState) (float64, error) { return value, nil }
}

// ActionConfig contains one Action's complete predictive planning semantics.
// External execution is deliberately absent and is bound separately by a
// managed Planning definition.
type ActionConfig struct {
	// Name is the stable lower-case qualified Action identity.
	Name string

	Description string

	Preconditions []Condition

	Effects []Condition

	// Cost computes the non-negative search edge cost. Nil defaults to 1.
	Cost CostFunc
}

// Action is an immutable predictive operation used only by Planners. It does
// not execute I/O and is not a model Tool.
type Action struct {
	name          string
	description   string
	preconditions []Condition
	effects       []Condition
	cost          CostFunc
}

func NewAction(config ActionConfig) (Action, error) {
	if !run.QualifiedName(config.Name).Valid() {
		return Action{}, fmt.Errorf("%w: invalid name %q", ErrInvalidAction, config.Name)
	}
	if !run.ValidDescription(config.Description) {
		return Action{}, fmt.Errorf("%w: Description must be non-empty, trimmed UTF-8 within %d bytes", ErrInvalidAction, run.MaxDescriptionBytes)
	}
	preconditions, err := canonicalizeConditions(slices.Clone(config.Preconditions))
	if err != nil {
		return Action{}, fmt.Errorf("%w: preconditions: %w", ErrInvalidAction, err)
	}
	effects, err := canonicalizeConditions(slices.Clone(config.Effects))
	if err != nil {
		return Action{}, fmt.Errorf("%w: effects: %w", ErrInvalidAction, err)
	}
	if len(effects) == 0 {
		return Action{}, fmt.Errorf("%w: at least one effect is required", ErrInvalidAction)
	}
	cost := config.Cost
	if cost == nil {
		cost = FixedCost(defaultActionCost)
	}
	action := Action{
		name: config.Name, description: config.Description,
		preconditions: preconditions, effects: effects, cost: cost,
	}
	if !action.changesState() {
		return Action{}, fmt.Errorf("%w: effects cannot change any state satisfying the preconditions", ErrInvalidAction)
	}
	return action, nil
}

func (a Action) Name() string { return a.name }

func (a Action) Description() string { return a.description }

// Preconditions returns an independently owned, key-sorted requirement set.
func (a Action) Preconditions() []Condition { return slices.Clone(a.preconditions) }

// Effects returns an independently owned, key-sorted prediction set.
func (a Action) Effects() []Condition { return slices.Clone(a.effects) }

func (a Action) Applicable(state WorldState) bool {
	return a.Valid() && state.Satisfies(a.preconditions...)
}

// Cost evaluates the Action's predicted edge cost against source. Panics,
// errors, negative values, and non-finite values are returned as
// ErrInvalidActionCost.
func (a Action) Cost(source WorldState) (cost float64, err error) {
	if !a.Valid() {
		return 0, fmt.Errorf("%w: invalid Action", ErrInvalidActionCost)
	}
	defer func() {
		if recovered := recover(); recovered != nil {
			cost = 0
			err = fmt.Errorf("%w: Action %q: %w", ErrInvalidActionCost, a.name,
				&run.CallbackPanicError{Operation: "Action.Cost", Value: recovered})
		}
	}()
	cost, err = a.cost(source)
	if err != nil {
		return 0, fmt.Errorf("%w: Action %q: %w", ErrInvalidActionCost, a.name, err)
	}
	if math.IsNaN(cost) || math.IsInf(cost, 0) || cost < 0 {
		return 0, fmt.Errorf("%w: Action %q returned %v", ErrInvalidActionCost, a.name, cost)
	}
	return cost, nil
}

// Predict returns the successor of an applicable Action. If its preconditions
// do not hold or the Action is invalid, it returns the source and false.
// Only a Sensor observes the effects of external execution.
func (a Action) Predict(source WorldState) (WorldState, bool) {
	if !a.Applicable(source) {
		return source, false
	}
	return source.applyAdmitted(a.effects), true
}

func (a Action) Valid() bool { return a.cost != nil }

func (a Action) changesState() bool {
	for _, effect := range a.effects {
		index, found := slices.BinarySearchFunc(a.preconditions, effect.key, func(condition Condition, key string) int {
			return strings.Compare(condition.key, key)
		})
		if !found || a.preconditions[index].truth != effect.truth {
			return true
		}
	}
	return false
}

// canonicalizeConditions owns the slice and can sort it in place.
func canonicalizeConditions(values []Condition) ([]Condition, error) {
	for index, condition := range values {
		if !condition.Valid() {
			return nil, fmt.Errorf("condition %d: %w", index, ErrInvalidCondition)
		}
	}
	slices.SortFunc(values, func(left, right Condition) int {
		return strings.Compare(left.key, right.key)
	})
	for index := 1; index < len(values); index++ {
		if values[index-1].key == values[index].key {
			return nil, fmt.Errorf("duplicate condition %q", values[index].key)
		}
	}
	return values, nil
}
