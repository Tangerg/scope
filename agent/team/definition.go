package team

import (
	"context"
	"fmt"
	"slices"

	"github.com/Tangerg/scope/agent/internal/strategy/restore"
	"github.com/Tangerg/scope/agent/run"
	"github.com/Tangerg/scope/jsonschema"
)

const executionStateKind = "team"

// definition coordinates background tasks through ordinary child Effects.
// It owns decision policy, not a scheduler, mailbox, model client, or session.
type definition struct {
	descriptor         run.Descriptor
	coordinator        run.ChildBinding
	workers            []run.ChildBinding
	maxTurns           run.Quota
	maxTasks           run.Quota
	maxConcurrentTasks uint32
	maxControlsPerTurn uint32
}

func newDefinition(config Config, input, output jsonschema.Schema) (*definition, error) {
	if !config.MaxTurns.Allows(1) {
		return nil, fmt.Errorf("%w: MaxTurns must admit one coordinator turn", ErrInvalidConfig)
	}
	if config.MaxConcurrentTasks == 0 || config.MaxControlsPerTurn == 0 {
		return nil, fmt.Errorf("%w: MaxConcurrentTasks and MaxControlsPerTurn must be positive", ErrInvalidConfig)
	}
	if err := validateCoordinator(config.Coordinator); err != nil {
		return nil, err
	}
	if err := validateWorkers(config.Workers); err != nil {
		return nil, err
	}
	descriptor, err := run.NewDescriptor(run.DescriptorConfig{
		Name: config.Name, Description: config.Description, InputSchema: input, OutputSchema: output,
	})
	if err != nil {
		return nil, fmt.Errorf("%w: descriptor: %w", ErrInvalidConfig, err)
	}
	return &definition{
		descriptor:         descriptor,
		coordinator:        config.Coordinator,
		workers:            slices.Clone(config.Workers),
		maxTurns:           config.MaxTurns,
		maxTasks:           config.MaxTasks,
		maxConcurrentTasks: config.MaxConcurrentTasks,
		maxControlsPerTurn: config.MaxControlsPerTurn,
	}, nil
}

func validateCoordinator(coordinator run.ChildBinding) error {
	turn, err := jsonschema.For[Turn]()
	if err != nil {
		return err
	}
	decision, err := jsonschema.For[Decision]()
	if err != nil {
		return err
	}
	if !coordinator.Valid() || !turn.Equal(coordinator.Program.Descriptor().InputSchema()) ||
		!decision.Equal(coordinator.Program.Descriptor().OutputSchema()) {
		return fmt.Errorf("%w: Coordinator must accept a Turn and return a Decision", ErrInvalidConfig)
	}
	return nil
}

// validateWorkers requires distinct names, because a TaskRequest selects its
// worker by name.
func validateWorkers(workers []run.ChildBinding) error {
	if len(workers) == 0 {
		return fmt.Errorf("%w: at least one worker is required", ErrInvalidConfig)
	}
	names := make(map[string]struct{}, len(workers))
	for index, worker := range workers {
		if !worker.Valid() {
			return fmt.Errorf("%w: Workers[%d] is unbound", ErrInvalidConfig, index)
		}
		name := worker.Program.Descriptor().Name()
		if _, duplicate := names[name]; duplicate {
			return fmt.Errorf("%w: duplicate worker %q", ErrInvalidConfig, name)
		}
		names[name] = struct{}{}
	}
	return nil
}

func (d *definition) boundPrograms() []run.Program[run.Payload, run.Payload] {
	programs := []run.Program[run.Payload, run.Payload]{d.coordinator.Program}
	for _, worker := range d.workers {
		programs = append(programs, worker.Program)
	}
	return programs
}

func (d *definition) configuration() any {
	return struct {
		Coordinator          run.ChildBinding
		Workers              []run.ChildBinding
		Turns, Tasks         run.Quota
		Concurrent, Controls uint32
	}{
		Coordinator: d.coordinator, Workers: d.workers, Turns: d.maxTurns, Tasks: d.maxTasks,
		Concurrent: d.maxConcurrentTasks, Controls: d.maxControlsPerTurn,
	}
}

func (d *definition) Descriptor() run.Descriptor {
	return d.descriptor
}

func (d *definition) Start(input run.Payload) (run.Execution, error) {
	return &execution{definition: d, state: executionState{WorkingState: input}}, nil
}

func (d *definition) Restore(ctx context.Context, point run.RestorePoint) (run.Execution, error) {
	decoded, err := restore.Decode(ctx, point.State, executionStateKind, ErrInvalidExecutionState, func(ctx context.Context, decoded *executionState) error {
		return decoded.restore(ctx, d, point)
	})
	if err != nil {
		return nil, err
	}
	return &execution{definition: d, state: decoded}, nil
}

func (d *definition) worker(name string) run.ChildBinding {
	for _, worker := range d.workers {
		if worker.Program.Descriptor().Name() == name {
			return worker
		}
	}
	return run.ChildBinding{}
}

var _ run.Definition = (*definition)(nil)
