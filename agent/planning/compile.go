package planning

import (
	"fmt"
	"slices"

	"github.com/samber/lo"

	"github.com/Tangerg/scope/agent/run"
	"github.com/Tangerg/scope/jsonschema"
)

// Config composes a Planner with the Programs that observe and change the
// world. Compile's input type parameter supplies the planning input schema.
type Config struct {
	Name        string
	Description string
	Goal        Goal
	Actions     []ActionBinding
	Planner     Planner
	// Sensor observes one complete WorldState from the planning input. It runs
	// before the first plan and after every attempt, and must not change the
	// world it observes. If it does not complete, Planning fails.
	Sensor run.ChildBinding
	// MaxActionAttempts bounds Action attempts. Its zero value is unlimited; a
	// finite zero is rejected because Planning must admit an Action.
	// This is an execution limit, not a Planner path-length constraint: a
	// lowest-cost plan may exceed the remaining attempts and finish Exhausted
	// even when a more expensive shorter plan could reach the Goal.
	MaxActionAttempts run.Quota
	// Revision identifies the callbacks Steps replay: the Planner, the cost
	// functions, and the child input functions.
	Revision string
}

func Compile[I any](compiler *run.Compiler, config Config) (run.Program[I, Output], error) {
	input, err := jsonschema.For[I]()
	if err != nil {
		return run.Program[I, Output]{}, err
	}
	binding, err := config.binding(input)
	if err != nil {
		return run.Program[I, Output]{}, err
	}
	return run.Bind[I, Output](compiler, binding)
}

func (c Config) binding(input jsonschema.Schema) (run.BindingConfig, error) {
	if c.Revision == "" {
		return run.BindingConfig{}, fmt.Errorf("%w: Revision is required", run.ErrInvalidProgram)
	}
	if !c.MaxActionAttempts.Allows(1) {
		return run.BindingConfig{}, fmt.Errorf("%w: MaxActionAttempts must admit one Action", ErrInvalidConfig)
	}
	if !c.Goal.Valid() || lo.IsNil(c.Planner) || !c.Sensor.Valid() {
		return run.BindingConfig{}, fmt.Errorf("%w: a Goal, Planner, and Sensor are required", ErrInvalidConfig)
	}
	observation, err := jsonschema.For[WorldState]()
	if err != nil {
		return run.BindingConfig{}, err
	}
	if sensor := c.Sensor.Program.Descriptor(); !input.Equal(sensor.InputSchema()) || !observation.Equal(sensor.OutputSchema()) {
		return run.BindingConfig{}, fmt.Errorf("%w: Sensor must map the planning input to a WorldState", ErrInvalidConfig)
	}
	output, err := jsonschema.For[Output]()
	if err != nil {
		return run.BindingConfig{}, err
	}
	descriptor, err := run.NewDescriptor(run.DescriptorConfig{
		Name: c.Name, Description: c.Description, InputSchema: input, OutputSchema: output,
	})
	if err != nil {
		return run.BindingConfig{}, fmt.Errorf("%w: descriptor: %w", ErrInvalidConfig, err)
	}
	def := &definition{
		descriptor:        descriptor,
		goal:              c.Goal,
		planner:           c.Planner,
		sensor:            c.Sensor,
		maxActionAttempts: c.MaxActionAttempts,
		actions:           slices.Clone(c.Actions),
		actionsByName:     make(map[string]int, len(c.Actions)),
	}
	type actionConfiguration struct {
		Name, Description      string
		Preconditions, Effects []Condition
		Child                  run.ChildBinding
	}
	actions := make([]actionConfiguration, len(c.Actions))
	children := []run.Program[run.Payload, run.Payload]{c.Sensor.Program}
	for index, binding := range c.Actions {
		action := binding.Action
		if !action.Valid() || !binding.Child.Valid() {
			return run.BindingConfig{}, fmt.Errorf("%w: Actions[%d]", ErrInvalidConfig, index)
		}
		if _, duplicate := def.actionsByName[action.name]; duplicate {
			return run.BindingConfig{}, fmt.Errorf("%w: duplicate Action %q", ErrInvalidConfig, action.name)
		}
		if binding.Input == nil && !input.Equal(binding.Child.Program.Descriptor().InputSchema()) {
			return run.BindingConfig{}, fmt.Errorf("%w: Action %q passes the planning input to a child with a different input schema", ErrInvalidConfig, action.name)
		}
		def.actionsByName[action.name] = index
		actions[index] = actionConfiguration{
			Name: action.name, Description: action.description,
			Preconditions: action.preconditions, Effects: action.effects, Child: binding.Child,
		}
		children = append(children, binding.Child.Program)
	}
	return run.BindingConfig{
		Definition: def, Children: children, Revision: c.Revision,
		Configuration: struct {
			Goal, Description string
			Conditions        []Condition
			Sensor            run.ChildBinding
			Actions           []actionConfiguration
			Attempts          run.Quota
		}{
			Goal: c.Goal.name, Description: c.Goal.description, Conditions: c.Goal.conditions,
			Sensor: c.Sensor, Actions: actions, Attempts: c.MaxActionAttempts,
		},
	}, nil
}
