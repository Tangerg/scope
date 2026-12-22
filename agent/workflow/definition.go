package workflow

import (
	"context"
	"fmt"
	"math"
	"slices"

	"github.com/Tangerg/scope/agent/internal/strategy/restore"
	"github.com/Tangerg/scope/agent/run"
)

const executionStateKind = "workflow"

// definition is an immutable managed Workflow Strategy.
type definition struct {
	descriptor run.Descriptor
	stages     []Stage
}

func newDefinition(config Config) (*definition, error) {
	if len(config.Stages) == 0 || uint64(len(config.Stages)) > math.MaxUint32 {
		return nil, fmt.Errorf("%w: Stages must contain 1 to %d entries", ErrInvalidConfig, uint64(math.MaxUint32))
	}
	stages := slices.Clone(config.Stages)
	identities := make(map[string]struct{}, len(stages))
	for index, stage := range stages {
		if !stage.Valid() {
			return nil, fmt.Errorf("%w: Stages[%d]: %w", ErrInvalidConfig, index, ErrInvalidStage)
		}
		if _, duplicate := identities[stage.shape.ID]; duplicate {
			return nil, fmt.Errorf("%w: duplicate Stage ID %q", ErrInvalidConfig, stage.shape.ID)
		}
		identities[stage.shape.ID] = struct{}{}
		if index > 0 && !stage.shape.InputSchema.Equal(stages[index-1].shape.OutputSchema) {
			return nil, fmt.Errorf(
				"%w: Stage %q input schema does not exactly match Stage %q output schema",
				ErrInvalidConfig, stage.shape.ID, stages[index-1].shape.ID,
			)
		}
	}
	descriptor, err := run.NewDescriptor(run.DescriptorConfig{
		Name: config.Name, Description: config.Description,
		InputSchema: stages[0].shape.InputSchema, OutputSchema: stages[len(stages)-1].shape.OutputSchema,
	})
	if err != nil {
		return nil, fmt.Errorf("%w: descriptor: %w", ErrInvalidConfig, err)
	}
	return &definition{descriptor: descriptor, stages: stages}, nil
}

func (d *definition) Descriptor() run.Descriptor {
	return d.descriptor
}

func (d *definition) Start(input run.Payload) (run.Execution, error) {
	return &execution{definition: d, input: input}, nil
}

// Restore rejects progress inconsistent with the exact definition bindings.
func (d *definition) Restore(ctx context.Context, point run.RestorePoint) (run.Execution, error) {
	decoded, err := restore.Decode(ctx, point.State, executionStateKind, ErrInvalidExecutionState, func(ctx context.Context, decoded *executionState) error {
		return decoded.restore(ctx, d, point)
	})
	if err != nil {
		return nil, err
	}
	return &execution{definition: d, input: point.Input, state: decoded}, nil
}

func (d *definition) boundPrograms() []run.Program[run.Payload, run.Payload] {
	var children []run.Program[run.Payload, run.Payload]
	for _, stage := range d.stages {
		for _, branch := range stage.children {
			children = append(children, branch.Child.Program)
		}
	}
	return children
}

// Topology returns a fresh, function-free projection of this definition.
func (d *definition) Topology() Topology {
	stages := make([]StageTopology, len(d.stages))
	for index, stage := range d.stages {
		stages[index] = stage.topology()
	}
	return Topology{Descriptor: d.descriptor, Stages: stages}
}

var _ run.Definition = (*definition)(nil)
