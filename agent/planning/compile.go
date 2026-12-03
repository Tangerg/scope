package planning

import (
	"fmt"

	"github.com/samber/lo"

	"github.com/Tangerg/scope/agent/run"
	"github.com/Tangerg/scope/jsonschema"
)

// Config binds a planner, its world sensor and executable actions. Compile's
// input type parameter supplies the schema of the opaque task input passed to
// the Sensor, ActionExecutors, and child input functions. Revision identifies
// the opaque callbacks Steps replay: the Planner, cost functions, and child
// input conversion. The Sensor and ActionExecutors run inside Effects and do
// not affect replay. The compiler hashes the declared planning domain.
type Config struct {
	Name        string
	Description string
	Goal        Goal
	Actions     []ActionBinding
	Planner     Planner
	Sensor      Sensor
	// MaxActionAttempts bounds external Action attempts. Its zero value is
	// unlimited; a finite zero is rejected because Planning must admit an Action.
	// This is an execution limit, not a Planner path-length constraint: a
	// lowest-cost plan may exceed the remaining attempts and finish Exhausted
	// even when a more expensive shorter plan could reach the Goal.
	MaxActionAttempts run.Quota
	Revision          string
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

// binding freezes each Action and its executor from the same registration.
// Steps receive the declarations. The dispatcher retains the executors.
func (c Config) binding(input jsonschema.Schema) (run.BindingConfig, error) {
	if c.Revision == "" {
		return run.BindingConfig{}, fmt.Errorf("%w: Revision is required", run.ErrInvalidProgram)
	}
	if !c.MaxActionAttempts.Allows(1) {
		return run.BindingConfig{}, fmt.Errorf("%w: MaxActionAttempts must admit one Action", ErrInvalidConfig)
	}
	if !c.Goal.Valid() || lo.IsNil(c.Planner) || lo.IsNil(c.Sensor) {
		return run.BindingConfig{}, ErrInvalidConfig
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
		maxActionAttempts: c.MaxActionAttempts,
		bindings:          make([]actionDeclaration, len(c.Actions)),
		bindingsByName:    make(map[string]int, len(c.Actions)),
	}
	dispatch := &dispatcher{definition: def, sensor: c.Sensor, executors: make([]ActionExecutor, len(c.Actions))}
	var children []run.Program[run.Payload, run.Payload]
	for index, binding := range c.Actions {
		if !binding.Valid() {
			return run.BindingConfig{}, fmt.Errorf("%w: Actions[%d]", ErrInvalidConfig, index)
		}
		declaration := binding.declaration
		name := declaration.action.Name()
		if _, duplicate := def.bindingsByName[name]; duplicate {
			return run.BindingConfig{}, fmt.Errorf("%w: duplicate Action %q", ErrInvalidConfig, name)
		}
		def.bindingsByName[name] = index
		def.bindings[index] = declaration
		dispatch.executors[index] = binding.executor
		if declaration.delegatesToChild() {
			if declaration.childInput == nil && !input.Equal(declaration.child.Program.Descriptor().InputSchema()) {
				return run.BindingConfig{}, fmt.Errorf("%w: Action %q passes the planning input to a child with a different input schema", ErrInvalidConfig, name)
			}
			children = append(children, declaration.child.Program)
		}
	}
	configuration := struct {
		Goal, Description string
		Conditions        []Condition
		Actions           []actionDeclaration
		Attempts          run.Quota
	}{
		Goal:        def.goal.Name(),
		Description: def.goal.Description(),
		Conditions:  def.goal.Conditions(),
		Actions:     def.bindings,
		Attempts:    def.maxActionAttempts,
	}
	return run.BindingConfig{
		Definition: def, Children: children, Dispatcher: dispatch, Revision: c.Revision,
		Configuration: configuration,
	}, nil
}
