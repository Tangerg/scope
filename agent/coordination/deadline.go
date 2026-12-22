package coordination

import (
	"context"
	"fmt"
	"time"

	"github.com/Tangerg/scope/agent/internal/strategy/awaited"
	"github.com/Tangerg/scope/agent/internal/strategy/restore"
	"github.com/Tangerg/scope/agent/run"
	"github.com/Tangerg/scope/jsonschema"
)

const deadlineStateKind = "coordination.deadline"

type deadlineDefinition struct{ descriptor run.Descriptor }

func newDeadline(name, description string) (*deadlineDefinition, error) {
	schema, err := jsonschema.For[time.Time]()
	if err != nil {
		return nil, err
	}
	descriptor, err := run.NewDescriptor(run.DescriptorConfig{Name: name, Description: description, InputSchema: schema, OutputSchema: schema})
	if err != nil {
		return nil, err
	}
	return &deadlineDefinition{descriptor: descriptor}, nil
}

func (d *deadlineDefinition) Descriptor() run.Descriptor {
	return d.descriptor
}

func (d *deadlineDefinition) Start(input run.Payload) (run.Execution, error) {
	return newDeadlineExecution(input)
}

func (d *deadlineDefinition) Restore(ctx context.Context, point run.RestorePoint) (run.Execution, error) {
	execution, err := newDeadlineExecution(point.Input)
	if err != nil {
		return nil, err
	}
	_, err = restore.Decode(ctx, point.State, deadlineStateKind, ErrInvalidExecutionState, func(context.Context, *deadlineState) error {
		timer, awaitErr := awaited.Single(point, ErrInvalidExecutionState)
		if awaitErr != nil {
			return awaitErr
		}
		if timer.Step != 1 {
			return ErrInvalidExecutionState
		}
		execution.timer = timer
		return nil
	})
	if err != nil {
		return nil, err
	}
	return execution, nil
}

// deadlineState is empty: a deadline that has stepped awaits its only timer.
type deadlineState struct{}

type deadlineExecution struct {
	deadline time.Time
	timer    run.EffectID
}

func newDeadlineExecution(input run.Payload) (*deadlineExecution, error) {
	deadline, err := input.Decode[time.Time]()
	if err != nil {
		return nil, fmt.Errorf("%w: decode deadline: %w", run.ErrInvalidPayload, err)
	}
	if deadline.IsZero() {
		return nil, fmt.Errorf("%w: absolute deadline is required", run.ErrInvalidPayload)
	}
	return &deadlineExecution{deadline: deadline}, nil
}

func (d *deadlineExecution) Step(ctx context.Context, turn run.Turn) (run.Transition, error) {
	if err := ctx.Err(); err != nil {
		return run.Transition{}, err
	}
	if turn.Step != 1 {
		return d.acceptTimer(turn.Messages)
	}
	if turn.Messages.Len() != 0 {
		return run.Transition{}, fmt.Errorf("%w: expected an empty first Turn", ErrInvalidProtocol)
	}
	effect, err := newTimerEffect(d.deadline)
	if err != nil {
		return run.Transition{}, err
	}
	d.timer = turn.EffectID(0)
	return run.Yield(0, []run.Effect{effect})
}

func (d *deadlineExecution) acceptTimer(messages run.Inbox) (run.Transition, error) {
	_, failure, err := awaited.Settlement[timerReached](d.timer, messages, ErrInvalidProtocol)
	if err != nil {
		return run.Transition{}, err
	}
	if failure != nil {
		return run.Fail(1, *failure)
	}
	output, err := run.EncodePayload(d.deadline)
	if err != nil {
		return run.Transition{}, err
	}
	return run.Complete(1, output)
}

func (d *deadlineExecution) Snapshot() (run.ExecutionState, error) {
	return run.NewExecutionState(deadlineStateKind, deadlineState{})
}

var _ run.Execution = (*deadlineExecution)(nil)

var _ run.Definition = (*deadlineDefinition)(nil)
