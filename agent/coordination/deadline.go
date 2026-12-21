package coordination

import (
	"context"
	"errors"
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
	deadline, err := input.Decode[time.Time]()
	if err != nil {
		return nil, fmt.Errorf("%w: decode deadline: %w", run.ErrInvalidPayload, err)
	}
	state := deadlineState{Deadline: deadline}
	if err := state.validate(); err != nil {
		return nil, fmt.Errorf("%w: %w", run.ErrInvalidPayload, err)
	}
	return &deadlineExecution{state: state}, nil
}

func (d *deadlineDefinition) Restore(ctx context.Context, point run.RestorePoint) (run.Execution, error) {
	decoded, err := restore.Decode(ctx, point.State, deadlineStateKind, ErrInvalidExecutionState, func(ctx context.Context, decoded *deadlineState) error {
		if err := decoded.validate(); err != nil {
			return fmt.Errorf("%w: %w", ErrInvalidExecutionState, err)
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	execution := &deadlineExecution{state: decoded}
	for timer := range point.Effects {
		if execution.timer.Valid() || timer.Step != 1 || timer.Index != 0 {
			return nil, ErrInvalidExecutionState
		}
		execution.timer = timer
	}
	return execution, nil
}

type deadlineState struct {
	Deadline time.Time `json:"deadline"`
}

// validate states the rule without classifying it: Start reports a breach as
// invalid input and Restore as invalid execution state.
func (d deadlineState) validate() error {
	if d.Deadline.IsZero() {
		return errors.New("absolute deadline is required")
	}
	return nil
}

type deadlineExecution struct {
	state deadlineState
	timer run.EffectID
}

func (d *deadlineExecution) Step(ctx context.Context, turn run.Turn) (run.Transition, error) {
	if err := ctx.Err(); err != nil {
		return run.Transition{}, err
	}
	if d.timer.Valid() {
		return d.acceptTimer(turn.Messages)
	}
	if turn.Step != 1 || turn.Messages.Len() != 0 {
		return run.Transition{}, fmt.Errorf("%w: expected an empty first Turn", ErrInvalidProtocol)
	}
	effect, err := newTimerEffect(d.state.Deadline)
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
	output, err := run.EncodePayload(d.state.Deadline)
	if err != nil {
		return run.Transition{}, err
	}
	return run.Complete(1, output)
}

func (d *deadlineExecution) Snapshot() (run.ExecutionState, error) {
	return run.NewExecutionState(deadlineStateKind, d.state)
}

var _ run.Execution = (*deadlineExecution)(nil)

var _ run.Definition = (*deadlineDefinition)(nil)
