package planning

import (
	"github.com/Tangerg/scope/agent/run"
	"github.com/Tangerg/scope/jsonschema"
)

type Config struct {
	Name        string
	Description string
	Goal        Goal
	Actions     []ActionBinding
	Planner     Planner
	// Sensor returns the complete WorldState for the planning input. It runs
	// before the first plan and after every attempt, and must not change the
	// world. If it does not complete, Planning fails.
	Sensor run.ChildBinding
	// MaxActionAttempts bounds the attempts of all actions. The zero value is
	// unlimited, and a limit of zero is an error. The Planner does not know the
	// limit: the cheapest plan can need more attempts than remain and end in
	// [OutcomeExhausted].
	MaxActionAttempts run.Quota
	// Revision names the Planner, the cost functions, and the child input
	// functions.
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
