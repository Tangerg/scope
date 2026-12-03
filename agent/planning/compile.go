package planning

import (
	"fmt"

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
	var zero run.Program[I, Output]

	if config.Revision == "" {
		return zero, fmt.Errorf("%w: Revision is required", run.ErrInvalidProgram)
	}
	in, err := jsonschema.For[I]()
	if err != nil {
		return zero, err
	}
	declarations, executors, err := splitActionBindings(config.Actions)
	if err != nil {
		return zero, err
	}
	def, err := newDefinition(config, in, declarations)
	if err != nil {
		return zero, err
	}
	dispatch, err := newDispatcher(def, config.Sensor, executors)
	if err != nil {
		return zero, err
	}
	type configuredAction struct {
		Name, Description      string
		Preconditions, Effects []Condition
		Policy                 run.EffectPolicy
		Child                  *run.ProgramRef `json:"child,omitzero"`
		Budget                 run.Budget
		Capabilities           run.CapabilitySet
	}
	var children []run.Program[run.Payload, run.Payload]
	actions := make([]configuredAction, 0, len(def.bindings))
	for _, b := range def.bindings {
		var child *run.ProgramRef
		if b.delegatesToChild() {
			children = append(children, b.child.Program)
			child = new(b.child.Program.ProgramRef())
		}
		a := b.action
		actions = append(actions, configuredAction{
			Name:          a.Name(),
			Description:   a.Description(),
			Preconditions: a.Preconditions(),
			Effects:       a.Effects(),
			Policy:        b.policy,
			Child:         child,
			Budget:        b.child.Budget,
			Capabilities:  b.child.Capabilities,
		})
	}
	configuration := struct {
		Goal, Description string
		Conditions        []Condition
		Actions           []configuredAction
		Attempts          run.Quota
	}{
		Goal:        def.goal.Name(),
		Description: def.goal.Description(),
		Conditions:  def.goal.Conditions(),
		Actions:     actions,
		Attempts:    def.maxActionAttempts,
	}
	return run.Bind[I, Output](compiler, run.BindingConfig{
		Definition: def, Children: children, Dispatcher: dispatch, Revision: config.Revision,
		Configuration: configuration,
	})
}

func splitActionBindings(bindings []ActionBinding) ([]actionDeclaration, []ActionExecutor, error) {
	declarations := make([]actionDeclaration, len(bindings))
	executors := make([]ActionExecutor, len(bindings))
	for index, binding := range bindings {
		if !binding.Valid() {
			return nil, nil, fmt.Errorf("%w: Actions[%d]", ErrInvalidConfig, index)
		}
		declarations[index], executors[index] = binding.declaration, binding.executor
	}
	return declarations, executors, nil
}
