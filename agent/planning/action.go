package planning

import (
	"fmt"
	"iter"
	"math"
	"slices"

	"github.com/Tangerg/scope/agent/run"
)

const defaultActionCost = 1

// CostFunc returns the cost of performing an Action in source: a finite number,
// zero or more. It keeps the rules for Step callbacks of
// [github.com/Tangerg/scope/agent].
type CostFunc func(source WorldState) (float64, error)

func FixedCost(value float64) CostFunc {
	return func(WorldState) (float64, error) { return value, nil }
}

type ActionConfig struct {
	// Name is a [run.QualifiedName].
	Name string

	Description string

	Preconditions []Condition

	Effects []Condition

	// Cost may be nil, which costs 1.
	Cost CostFunc
}

// Action describes when a step of a plan applies and what it is predicted to
// change. An [ActionBinding] names the Program that performs it.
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
	required := WorldState{conditions: preconditions}
	if required.Satisfies(effects...) {
		return Action{}, fmt.Errorf("%w: effects cannot change any state satisfying the preconditions", ErrInvalidAction)
	}
	cost := config.Cost
	if cost == nil {
		cost = FixedCost(defaultActionCost)
	}
	return Action{
		name: config.Name, description: config.Description,
		preconditions: preconditions, effects: effects, cost: cost,
	}, nil
}

func (a Action) Name() string { return a.name }

func (a Action) Description() string { return a.description }

// Preconditions yields the preconditions in key order.
func (a Action) Preconditions() iter.Seq[Condition] { return slices.Values(a.preconditions) }

// Effects yields the predicted effects in key order.
func (a Action) Effects() iter.Seq[Condition] { return slices.Values(a.effects) }

func (a Action) Applicable(state WorldState) bool {
	return a.Valid() && state.Satisfies(a.preconditions...)
}

// Cost returns the cost of a in source. A panic, an error, or an invalid cost
// of the CostFunc is ErrInvalidActionCost.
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

// Predict returns source with the effects of a. If a does not apply to source,
// it returns source and false.
func (a Action) Predict(source WorldState) (WorldState, bool) {
	if !a.Applicable(source) {
		return source, false
	}
	return source.applyAdmitted(a.effects), true
}

func (a Action) Valid() bool { return a.cost != nil }
