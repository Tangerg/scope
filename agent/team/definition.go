package team

import (
	"context"
	"fmt"

	"github.com/Tangerg/scope/agent/internal/strategy/restore"
	"github.com/Tangerg/scope/agent/run"
	"github.com/Tangerg/scope/jsonschema"
)

const stateKind = "team"

func validateCoordinatorContract(binding run.ChildBinding) error {
	inputSchema, err := jsonschema.For[Turn]()
	if err != nil {
		return err
	}
	outputSchema, err := jsonschema.For[Decision]()
	if err != nil {
		return err
	}
	if !inputSchema.Equal(binding.Program.Descriptor().InputSchema()) ||
		!outputSchema.Equal(binding.Program.Descriptor().OutputSchema()) {
		return fmt.Errorf("%w: coordinator must accept Turn and return Decision", ErrInvalidConfig)
	}
	return nil
}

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

func newDefinition(config Config, stateSchema, outputSchema jsonschema.Schema) (*definition, error) {
	if !config.MaxTurns.Allows(1) {
		return nil, fmt.Errorf("%w: MaxTurns must admit one coordinator turn", ErrInvalidConfig)
	}
	if !config.Coordinator.Valid() || len(config.Workers) == 0 || !stateSchema.Valid() ||
		!outputSchema.Valid() ||
		config.MaxConcurrentTasks == 0 || config.MaxControlsPerTurn == 0 {
		return nil, ErrInvalidConfig
	}
	coordinator := config.Coordinator
	if err := validateCoordinatorContract(coordinator); err != nil {
		return nil, err
	}
	workers, err := newWorkerBindings(config.Workers)
	if err != nil {
		return nil, err
	}
	descriptor, err := run.NewDescriptor(run.DescriptorConfig{
		Name: config.Name, Description: config.Description, InputSchema: stateSchema, OutputSchema: outputSchema,
	})
	if err != nil {
		return nil, fmt.Errorf("%w: %w", ErrInvalidConfig, err)
	}
	return &definition{descriptor: descriptor, coordinator: coordinator, workers: workers,
		maxTurns: config.MaxTurns, maxTasks: config.MaxTasks,
		maxConcurrentTasks: config.MaxConcurrentTasks, maxControlsPerTurn: config.MaxControlsPerTurn}, nil
}

func newWorkerBindings(configs []run.ChildBinding) ([]run.ChildBinding, error) {
	workers := make([]run.ChildBinding, 0, len(configs))
	for _, worker := range configs {
		if !worker.Valid() {
			return nil, ErrInvalidConfig
		}
		child := worker
		for _, previous := range workers {
			if previous.Program.Descriptor().Name() == child.Program.Descriptor().Name() {
				return nil, fmt.Errorf("%w: duplicate worker name", ErrInvalidConfig)
			}
		}
		workers = append(workers, child)
	}
	return workers, nil
}

func (d *definition) Descriptor() run.Descriptor {
	return d.descriptor
}

func (d *definition) Start(input run.Payload) (run.Execution, error) {
	return &execution{definition: d, state: executionState{WorkingState: input}}, nil
}

func (d *definition) Restore(ctx context.Context, point run.RestorePoint) (run.Execution, error) {
	decoded, err := restore.Decode(ctx, point.State, stateKind, ErrInvalidExecutionState, func(ctx context.Context, decoded *executionState) error {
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
