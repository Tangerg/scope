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

const timerStateKind = "coordination.timer"

type TimerConfig[T any] struct {
	Name        string
	Description string
	// Until returns the instant to wait for, given when the timer started and the
	// value it holds. The timer calls it once, in its first Step, so it must be
	// bounded, deterministic and side-effect-free. An instant that has passed ends
	// the wait at once, and the zero one is an error.
	Until func(started time.Time, value T) time.Time
	// Revision identifies Until.
	Revision string
}

// CompileTimer returns the Program that holds its input until an instant and
// then completes with it. The instant stays the same across recovery.
func CompileTimer[T any](build run.Build, config TimerConfig[T]) (run.Program[T, T], error) {
	var zero run.Program[T, T]
	if config.Until == nil || config.Revision == "" {
		return zero, fmt.Errorf("%w: Until and Revision are required", ErrInvalidConfig)
	}
	schema, err := jsonschema.For[T]()
	if err != nil {
		return zero, err
	}
	descriptor, err := run.NewDescriptor(run.DescriptorConfig{Name: config.Name, Description: config.Description, InputSchema: schema, OutputSchema: schema})
	if err != nil {
		return zero, err
	}
	until := config.Until
	return build.Bind[T, T](run.BindingConfig{
		Definition: &timerDefinition{descriptor: descriptor, until: func(started time.Time, held run.Payload) (time.Time, error) {
			value, err := held.Decode[T]()
			if err != nil {
				return time.Time{}, err
			}
			return until(started, value), nil
		}},
		Revision: config.Revision,
	})
}

type timerDefinition struct {
	descriptor run.Descriptor
	until      func(started time.Time, held run.Payload) (time.Time, error)
}

func (t *timerDefinition) Descriptor() run.Descriptor { return t.descriptor }

func (t *timerDefinition) Start(input run.Payload) (run.Execution, error) {
	return &timerExecution{definition: t, held: input}, nil
}

func (t *timerDefinition) Restore(ctx context.Context, point run.RestorePoint) (run.Execution, error) {
	state, err := restore.Decode(ctx, point.State, timerStateKind, ErrInvalidExecutionState, func(_ context.Context, state *timerState) error {
		if state.Until.IsZero() {
			return ErrInvalidExecutionState
		}
		return awaited.None(point, ErrInvalidExecutionState)
	})
	if err != nil {
		return nil, err
	}
	return &timerExecution{definition: t, held: point.Input, state: state}, nil
}

type timerState struct {
	Until time.Time `json:"until"`
}

type timerExecution struct {
	definition *timerDefinition
	held       run.Payload
	state      timerState
}

func (t *timerExecution) Snapshot() (run.ExecutionState, error) {
	return run.NewExecutionState(timerStateKind, t.state)
}

func (t *timerExecution) Step(ctx context.Context, turn run.Turn) (run.Transition, error) {
	if err := ctx.Err(); err != nil {
		return run.Transition{}, err
	}
	if len(turn.Inbox.Messages()) != 0 {
		return run.Transition{}, ErrInvalidProtocol
	}
	if turn.Step == 1 {
		until, err := t.definition.until(turn.At, t.held)
		if err != nil {
			return run.Transition{}, err
		}
		if until.IsZero() {
			return run.Transition{}, errors.New("coordination: the timer has no instant to wait for")
		}
		t.state.Until = until
	}
	if turn.At.Before(t.state.Until) {
		return run.YieldUntil(t.state.Until, nil)
	}
	return run.Complete(t.held)
}
