package planning

import (
	"context"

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
	return &execution{definition: d, state: state, excluded: make(excludedActions)}, nil
}

// Restore recreates a Planning Execution solely from its opaque state and this
// exact definition.
func (d *definition) Restore(ctx context.Context, state run.ExecutionState) (run.Execution, error) {
	excluded := make(excludedActions)
	decoded, err := restore.Decode(ctx, state, executionStateKind, ErrInvalidExecutionState, func(ctx context.Context, decoded *executionState) error {
		return decoded.restore(ctx, d, excluded)
	})
	if err != nil {
		return nil, err
	}
	return &execution{definition: d, state: decoded, excluded: excluded}, nil
}

func (d *definition) binding(name string) (actionDeclaration, bool) {
	index, found := d.bindingsByName[name]
	if !found {
		return actionDeclaration{}, false
	}
	return d.bindings[index], true
}

var _ run.Definition = (*definition)(nil)
