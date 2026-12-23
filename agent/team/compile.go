package team

import (
	"github.com/Tangerg/scope/agent/run"
	"github.com/Tangerg/scope/jsonschema"
)

type Config struct {
	Name        string
	Description string
	// Coordinator takes a [Turn] and returns a [Decision].
	Coordinator run.ChildBinding
	Workers     []run.ChildBinding
	// MaxTurns bounds the turns of the coordinator. The zero value is
	// unlimited, and a limit of zero is an error.
	MaxTurns run.Quota
	// MaxTasks bounds the tasks requested, including those whose start is
	// rejected. The zero value is unlimited, and a limit of zero forbids tasks.
	MaxTasks run.Quota
	// MaxConcurrentTasks bounds the tasks that have not ended. It must be
	// positive.
	MaxConcurrentTasks uint32
	// MaxControlsPerTurn bounds the controls of one Decision. It must be
	// positive.
	MaxControlsPerTurn uint32
}

func Compile[I, O any](build run.Build, config Config) (run.Program[I, O], error) {
	var zero run.Program[I, O]

	input, err := jsonschema.For[I]()
	if err != nil {
		return zero, err
	}
	output, err := jsonschema.For[O]()
	if err != nil {
		return zero, err
	}
	definition, err := newDefinition(config, input, output)
	if err != nil {
		return zero, err
	}
	return build.Bind[I, O](run.BindingConfig{
		Definition: definition, Children: definition.boundPrograms(),
		Configuration: definition.configuration(),
	})
}
