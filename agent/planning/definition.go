package planning

import (
	"context"
	"fmt"

	"github.com/Tangerg/scope/agent/internal/strategy/restore"
	"github.com/Tangerg/scope/agent/run"
)

const executionStateKind = "planning"

// definition is an immutable Planning Strategy definition. It contains no
// Sensor or ActionExecutor; those I/O capabilities belong to its
// Program-bound dispatcher.
// Failed and unconfirmed Action names remain excluded for this definition's
// entire execution, including after WorldState changes. Restore enforces this
// admission policy; portable Output validation only checks attempt facts.
type definition struct {
	descriptor        run.Descriptor
	goal              Goal
	bindings          []actionDeclaration
	bindingsByName    map[string]int
	planner           Planner
	maxActionAttempts run.Quota
}

func (d *definition) Descriptor() run.Descriptor {
	return d.descriptor
}

func (d *definition) Start(input run.Payload) (run.Execution, error) {
	state := executionState{Input: input}
	return &execution{definition: d, state: state}, nil
}

// Restore recreates a Planning Execution solely from its opaque state and this
// exact definition.
func (d *definition) Restore(ctx context.Context, state run.ExecutionState) (run.Execution, error) {
	decoded, err := restore.Decode(ctx, state, executionStateKind, ErrInvalidExecutionState, func(ctx context.Context, decoded executionState) error {
		return decoded.validate(ctx, d)
	})
	if err != nil {
		return nil, err
	}
	return &execution{definition: d, state: decoded}, nil
}

func (d *definition) binding(name string) (actionDeclaration, bool) {
	index, found := d.bindingsByName[name]
	if !found {
		return actionDeclaration{}, false
	}
	return d.bindings[index], true
}

func (d *definition) problem(state executionState) Problem {
	excluded := make(map[string]struct{}, len(state.Attempts))
	for _, attempt := range state.Attempts {
		if attempt.excluded() {
			excluded[string(attempt.ActionName)] = struct{}{}
		}
	}
	actions := make([]Action, 0, len(d.bindings))
	for _, binding := range d.bindings {
		if _, found := excluded[binding.action.name]; !found {
			actions = append(actions, binding.action)
		}
	}
	return Problem{initial: state.WorldState, goal: d.goal, actions: actions}
}

func (d *definition) validateActionHistory(ctx context.Context, attempts []Attempt) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	excluded := make(map[string]struct{}, len(attempts))
	for index, attempt := range attempts {
		if err := ctx.Err(); err != nil {
			return err
		}
		if err := attempt.Validate(); err != nil {
			return fmt.Errorf("attempt %d: %w", index, err)
		}
		if _, found := d.binding(string(attempt.ActionName)); !found {
			return fmt.Errorf("attempt references unknown Action %q", attempt.ActionName)
		}
		if _, present := excluded[string(attempt.ActionName)]; present {
			return fmt.Errorf("Action %q was attempted after exclusion", attempt.ActionName)
		}
		if attempt.excluded() {
			excluded[string(attempt.ActionName)] = struct{}{}
		}
	}
	return ctx.Err()
}

var _ run.Definition = (*definition)(nil)
