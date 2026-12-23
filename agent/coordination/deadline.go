package coordination

import (
	"context"
	"errors"
	"time"

	"github.com/Tangerg/scope/agent/internal/strategy/awaited"
	"github.com/Tangerg/scope/agent/internal/strategy/restore"
	"github.com/Tangerg/scope/agent/run"
	"github.com/Tangerg/scope/jsonschema"
)

const deadlineStateKind = "coordination.deadline"

type DeadlineConfig struct {
	Name        string
	Description string
}

// CompileDeadline returns the Program that completes with its input once that
// absolute instant is reached.
func CompileDeadline(build run.Build, config DeadlineConfig) (run.Program[time.Time, time.Time], error) {
	var zero run.Program[time.Time, time.Time]
	instant, err := jsonschema.For[time.Time]()
	if err != nil {
		return zero, err
	}
	descriptor, err := run.NewDescriptor(run.DescriptorConfig{Name: config.Name, Description: config.Description, InputSchema: instant, OutputSchema: instant})
	if err != nil {
		return zero, err
	}
	return build.Bind[time.Time, time.Time](run.BindingConfig{Definition: &deadlineDefinition{descriptor: descriptor}})
}

type deadlineDefinition struct{ descriptor run.Descriptor }

func (d *deadlineDefinition) Descriptor() run.Descriptor { return d.descriptor }

func (d *deadlineDefinition) Start(input run.Payload) (run.Execution, error) {
	deadline, err := input.Decode[time.Time]()
	if err != nil {
		return nil, err
	}
	if deadline.IsZero() {
		return nil, errors.New("coordination: an absolute deadline is required")
	}
	return &deadlineExecution{input: input, deadline: deadline}, nil
}

func (d *deadlineDefinition) Restore(ctx context.Context, point run.RestorePoint) (run.Execution, error) {
	if _, err := restore.Decode(ctx, point.State, deadlineStateKind, ErrInvalidExecutionState, func(context.Context, *deadlineState) error {
		return awaited.None(point, ErrInvalidExecutionState)
	}); err != nil {
		return nil, err
	}
	return d.Start(point.Input)
}

type deadlineState struct{}

type deadlineExecution struct {
	input    run.Payload
	deadline time.Time
}

func (d *deadlineExecution) Snapshot() (run.ExecutionState, error) {
	return run.NewExecutionState(deadlineStateKind, deadlineState{})
}

func (d *deadlineExecution) Step(ctx context.Context, turn run.Turn) (run.Transition, error) {
	if err := ctx.Err(); err != nil {
		return run.Transition{}, err
	}
	if len(turn.Inbox.Messages()) != 0 {
		return run.Transition{}, ErrInvalidProtocol
	}
	if turn.At.Before(d.deadline) {
		return run.YieldUntil(d.deadline, nil)
	}
	return run.Complete(d.input)
}
