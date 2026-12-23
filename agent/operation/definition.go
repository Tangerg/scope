package operation

import (
	"context"

	"github.com/Tangerg/scope/agent/run"
)

const executionStateKind = "operation"

var callPosition = run.EffectPosition{Step: 1}

type definition struct {
	descriptor run.Descriptor
	policy     run.EffectPolicy
}

func (d *definition) Descriptor() run.Descriptor { return d.descriptor }

func (d *definition) Start(input run.Payload) (run.Execution, error) {
	return &execution{input: input, policy: d.policy}, nil
}

func (d *definition) Restore(_ context.Context, point run.RestorePoint) (run.Execution, error) {
	if _, err := point.State.Decode[executionState](executionStateKind); err != nil {
		return nil, err
	}
	return d.Start(point.Input)
}

func (d *definition) ValidateResolution(_ run.Effect, _ any, _, resolution run.Settlement) error {
	if resolution.Status() != run.SettlementStatusSucceeded {
		return nil
	}
	_, err := d.descriptor.AdmitOutput(resolution.Payload())
	return err
}

type executionState struct{}

type declaredCall struct{}

type execution struct {
	input  run.Payload
	policy run.EffectPolicy
}

func (e *execution) Step(ctx context.Context, turn run.Turn) (run.Transition, error) {
	if err := ctx.Err(); err != nil {
		return run.Transition{}, err
	}
	if turn.Step == callPosition.Step {
		return e.declare()
	}
	messages := turn.Inbox.Messages()
	if len(messages) != 1 {
		return run.Transition{}, ErrInvalidProtocol
	}
	completion, ok := messages[0].(run.Completion)
	if !ok || completion.Effect != callPosition.ID(turn.Process) {
		return run.Transition{}, ErrInvalidProtocol
	}
	if failure, failed := completion.Outcome.Failure(); failed {
		return run.Fail(failure)
	}
	return run.Complete(completion.Outcome.Payload())
}

func (e *execution) declare() (run.Transition, error) {
	payload, err := run.EncodePayload(declaredCall{})
	if err != nil {
		return run.Transition{}, err
	}
	effect, err := run.NewDispatcherEffect(payload, e.policy)
	if err != nil {
		return run.Transition{}, err
	}
	return run.Yield([]run.Effect{effect})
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
