package operation

import (
	"context"

	"github.com/Tangerg/scope/agent/internal/strategy/awaited"
	"github.com/Tangerg/scope/agent/internal/strategy/restore"
	"github.com/Tangerg/scope/agent/run"
)

const executionStateKind = "operation"

type definition struct {
	descriptor run.Descriptor
	policy     run.EffectPolicy
}

func (d *definition) Descriptor() run.Descriptor { return d.descriptor }

func (d *definition) Start(input run.Payload) (run.Execution, error) {
	return &execution{input: input, policy: d.policy}, nil
}

func (d *definition) Restore(ctx context.Context, point run.RestorePoint) (run.Execution, error) {
	resumed := &execution{input: point.Input, policy: d.policy}
	_, err := restore.Decode(ctx, point.State, executionStateKind, ErrInvalidExecutionState, func(context.Context, *executionState) (err error) {
		resumed.call, err = awaited.Single(point, ErrInvalidExecutionState)
		if err == nil && resumed.call.Step != 1 {
			err = ErrInvalidExecutionState
		}
		return err
	})
	if err != nil {
		return nil, err
	}
	return resumed, nil
}

// ValidateResolution holds a Host's evidence of success to the output contract,
// because that evidence becomes the output.
func (d *definition) ValidateResolution(_ run.Effect, _ any, _, resolution run.Settlement) error {
	if resolution.Status() != run.SettlementStatusSucceeded {
		return nil
	}
	_, err := d.descriptor.AdmitOutput(resolution.Payload())
	return err
}

// executionState is empty: an operation that has stepped awaits its only call,
// and the log already owns the input.
type executionState struct{}

// declaredCall is the Effect payload. The Program identifies the call and the
// input reaches the dispatcher as its operand, so the Effect repeats neither.
type declaredCall struct{}

type execution struct {
	input  run.Payload
	policy run.EffectPolicy
	call   run.EffectID
}

func (e *execution) Step(ctx context.Context, turn run.Turn) (run.Transition, error) {
	if err := ctx.Err(); err != nil {
		return run.Transition{}, err
	}
	if !e.call.Valid() {
		return e.declare(turn)
	}
	if turn.Messages.Len() != 1 {
		return run.Transition{}, ErrInvalidProtocol
	}
	completion, ok := turn.Messages.At(0).(run.Completion)
	if !ok || completion.Effect != e.call {
		return run.Transition{}, ErrInvalidProtocol
	}
	if failure, failed := completion.Outcome.Failure(); failed {
		return run.Fail(1, failure)
	}
	return run.Complete(1, completion.Outcome.Payload())
}

func (e *execution) declare(turn run.Turn) (run.Transition, error) {
	payload, err := run.EncodePayload(declaredCall{})
	if err != nil {
		return run.Transition{}, err
	}
	effect, err := run.NewDispatcherEffect(payload, e.policy)
	if err != nil {
		return run.Transition{}, err
	}
	e.call = turn.EffectID(0)
	return run.Yield(0, []run.Effect{effect})
}

func (e *execution) Operand(run.EffectID) any { return e.input }

func (e *execution) Snapshot() (run.ExecutionState, error) {
	return run.NewExecutionState(executionStateKind, executionState{})
}

var (
	_ run.Definition          = (*definition)(nil)
	_ run.ResolutionValidator = (*definition)(nil)
	_ run.OperandSource       = (*execution)(nil)
)
