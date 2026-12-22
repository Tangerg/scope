package planning

import (
	"context"

	"github.com/Tangerg/scope/agent/internal/strategy/restore"
	"github.com/Tangerg/scope/agent/run"
)

const executionStateKind = "planning"

// Failed and unconfirmed Action names remain excluded for this definition's
// entire execution, including after WorldState changes. Restore enforces this
// admission policy; portable Output validation only checks attempt facts.
type definition struct {
	descriptor        run.Descriptor
	goal              Goal
	actions           []ActionBinding
	actionsByName     map[string]int
	planner           Planner
	sensor            run.ChildBinding
	maxActionAttempts run.Quota
}

func (d *definition) Descriptor() run.Descriptor {
	return d.descriptor
}

func (d *definition) Start(input run.Payload) (run.Execution, error) {
	return &execution{definition: d, input: input}, nil
}

func (d *definition) Restore(ctx context.Context, point run.RestorePoint) (run.Execution, error) {
	decoded, err := restore.Decode(ctx, point.State, executionStateKind, ErrInvalidExecutionState, func(ctx context.Context, decoded *executionState) error {
		return decoded.restore(ctx, d, point)
	})
	if err != nil {
		return nil, err
	}
	return &execution{definition: d, input: point.Input, state: decoded}, nil
}

func (d *definition) action(name string) (ActionBinding, bool) {
	index, found := d.actionsByName[name]
	if !found {
		return ActionBinding{}, false
	}
	return d.actions[index], true
}

var _ run.Definition = (*definition)(nil)
