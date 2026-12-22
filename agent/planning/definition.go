package planning

import (
	"context"
	"fmt"
	"slices"

	"github.com/samber/lo"

	"github.com/Tangerg/scope/agent/internal/strategy/restore"
	"github.com/Tangerg/scope/agent/run"
	"github.com/Tangerg/scope/jsonschema"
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

func newDefinition(config Config, input jsonschema.Schema) (*definition, error) {
	if config.Revision == "" {
		return nil, fmt.Errorf("%w: Revision is required", run.ErrInvalidProgram)
	}
	if !config.MaxActionAttempts.Allows(1) {
		return nil, fmt.Errorf("%w: MaxActionAttempts must admit one Action", ErrInvalidConfig)
	}
	if !config.Goal.Valid() || lo.IsNil(config.Planner) || !config.Sensor.Valid() {
		return nil, fmt.Errorf("%w: a Goal, Planner, and Sensor are required", ErrInvalidConfig)
	}
	observation, err := jsonschema.For[WorldState]()
	if err != nil {
		return nil, err
	}
	if sensor := config.Sensor.Program.Descriptor(); !input.Equal(sensor.InputSchema()) || !observation.Equal(sensor.OutputSchema()) {
		return nil, fmt.Errorf("%w: Sensor must map the planning input to a WorldState", ErrInvalidConfig)
	}
	actionsByName, err := indexActions(config.Actions, input)
	if err != nil {
		return nil, err
	}
	output, err := jsonschema.For[Output]()
	if err != nil {
		return nil, err
	}
	descriptor, err := run.NewDescriptor(run.DescriptorConfig{
		Name: config.Name, Description: config.Description, InputSchema: input, OutputSchema: output,
	})
	if err != nil {
		return nil, fmt.Errorf("%w: descriptor: %w", ErrInvalidConfig, err)
	}
	return &definition{
		descriptor:        descriptor,
		goal:              config.Goal,
		actions:           slices.Clone(config.Actions),
		actionsByName:     actionsByName,
		planner:           config.Planner,
		sensor:            config.Sensor,
		maxActionAttempts: config.MaxActionAttempts,
	}, nil
}

// indexActions admits the configured bindings and maps each Action name to its
// position among them.
func indexActions(bindings []ActionBinding, input jsonschema.Schema) (map[string]int, error) {
	positions := make(map[string]int, len(bindings))
	for position, binding := range bindings {
		if !binding.Action.Valid() || !binding.Child.Valid() {
			return nil, fmt.Errorf("%w: Actions[%d] requires an Action and a Child", ErrInvalidConfig, position)
		}
		name := binding.Action.name
		if _, duplicate := positions[name]; duplicate {
			return nil, fmt.Errorf("%w: duplicate Action %q", ErrInvalidConfig, name)
		}
		if binding.Input == nil && !input.Equal(binding.Child.Program.Descriptor().InputSchema()) {
			return nil, fmt.Errorf("%w: Action %q passes the planning input to a child with a different input schema", ErrInvalidConfig, name)
		}
		positions[name] = position
	}
	return positions, nil
}

func (d *definition) boundPrograms() []run.Program[run.Payload, run.Payload] {
	programs := []run.Program[run.Payload, run.Payload]{d.sensor.Program}
	for _, binding := range d.actions {
		programs = append(programs, binding.Child.Program)
	}
	return programs
}

// configuration is everything declared here that is not a callback, which the
// Revision identifies instead.
func (d *definition) configuration() any {
	type actionConfiguration struct {
		Name, Description      string
		Preconditions, Effects []Condition
		Child                  run.ChildBinding
	}
	actions := make([]actionConfiguration, len(d.actions))
	for position, binding := range d.actions {
		action := binding.Action
		actions[position] = actionConfiguration{
			Name: action.name, Description: action.description,
			Preconditions: action.preconditions, Effects: action.effects, Child: binding.Child,
		}
	}
	return struct {
		Goal, Description string
		Conditions        []Condition
		Sensor            run.ChildBinding
		Actions           []actionConfiguration
		Attempts          run.Quota
	}{
		Goal: d.goal.name, Description: d.goal.description, Conditions: d.goal.conditions,
		Sensor: d.sensor, Actions: actions, Attempts: d.maxActionAttempts,
	}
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
