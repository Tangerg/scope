package planning

import (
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

func Compile[I any](build run.Build, config Config) (run.Program[I, Output], error) {
	var zero run.Program[I, Output]

	input, err := jsonschema.For[I]()
	if err != nil {
		return zero, err
	}
	definition, err := newDefinition(config, input)
	if err != nil {
		return zero, err
	}
	return build.Bind[I, Output](run.BindingConfig{
		Definition: definition, Children: definition.boundPrograms(), Revision: config.Revision,
		Configuration: definition.configuration(),
	})
}
