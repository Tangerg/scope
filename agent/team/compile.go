package team

import (
	"github.com/Tangerg/scope/agent/run"
	"github.com/Tangerg/scope/jsonschema"
)

// Config grants the coordinator and workers their exact programs and resource
// authority. Input and output schemas come from Compile's type parameters.
// The coordinator and worker bindings enter the Program identity through
// the static child set. The configuration records the role of each binding.
type Config struct {
	Name        string
	Description string
	// Coordinator must accept Turn and return Decision with exactly their
	// jsonschema.For contracts. It may itself be any Strategy.
	Coordinator run.ChildBinding
	Workers     []run.ChildBinding
	// MaxTurns is unlimited by default; a finite zero cannot admit the first turn.
	MaxTurns run.Quota
	// MaxTasks counts every task attempt, including rejected starts. It is
	// unlimited by default; a finite zero forbids worker starts.
	MaxTasks run.Quota
	// MaxConcurrentTasks counts admitted tasks until their drained outcomes
	// have been observed.
	MaxConcurrentTasks uint32
	// MaxControlsPerTurn bounds each Decision's controls independently of
	// cumulative work.
	MaxControlsPerTurn uint32
}

func Compile[I, O any](compiler *run.Compiler, config Config) (run.Program[I, O], error) {
	var zero run.Program[I, O]

	in, err := jsonschema.For[I]()
	if err != nil {
		return zero, err
	}
	out, err := jsonschema.For[O]()
	if err != nil {
		return zero, err
	}
	def, err := newDefinition(config, in, out)
	if err != nil {
		return zero, err
	}
	children := []run.Program[run.Payload, run.Payload]{def.coordinator.Program}
	for _, worker := range def.workers {
		children = append(children, worker.Program)
	}
	configuration := struct {
		Coordinator          run.ChildBinding
		Workers              []run.ChildBinding
		Turns, Tasks         run.Quota
		Concurrent, Controls uint32
	}{def.coordinator, def.workers, def.maxTurns, def.maxTasks, def.maxConcurrentTasks, def.maxControlsPerTurn}
	return run.Bind[I, O](compiler, run.BindingConfig{
		Definition:    def,
		Children:      children,
		Configuration: configuration,
	})
}
