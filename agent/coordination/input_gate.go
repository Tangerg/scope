package coordination

import (
	"context"
	"fmt"

	"github.com/Tangerg/scope/agent/internal/strategy/awaited"
	"github.com/Tangerg/scope/agent/internal/strategy/restore"
	"github.com/Tangerg/scope/agent/run"
)

const (
	inputGateStateKind = "coordination.input_gate"
	inputGateWaitKey   = "coordination.input"
)

type inputGateDefinition struct {
	descriptor run.Descriptor
	wait       run.Wait
}

func newInputGate(name, description string, policy InputGate) (*inputGateDefinition, error) {
	key, err := run.ParseWaitKey(inputGateWaitKey)
	if err != nil {
		return nil, err
	}
	wait := run.Wait{Key: key, AnswerSchema: policy.AnswerSchema, MaxAnswerBytes: policy.MaxAnswerBytes}
	if !wait.Valid() || !wait.AnswerSchema.Valid() {
		return nil, ErrInvalidConfig
	}
	descriptor, err := run.NewDescriptor(run.DescriptorConfig{Name: name, Description: description, InputSchema: policy.RequestSchema, OutputSchema: wait.AnswerSchema})
	if err != nil {
		return nil, err
	}
	return &inputGateDefinition{descriptor: descriptor, wait: wait}, nil
}

func (i *inputGateDefinition) Descriptor() run.Descriptor { return i.descriptor }

func (i *inputGateDefinition) Start(input run.Payload) (run.Execution, error) {
	return &inputGateExecution{definition: i, state: inputGateState{Request: input}}, nil
}

func (i *inputGateDefinition) Restore(ctx context.Context, point run.RestorePoint) (run.Execution, error) {
	value, err := restore.Decode(ctx, point.State, inputGateStateKind, ErrInvalidExecutionState, func(_ context.Context, value *inputGateState) error {
		if value.Request.Valid() {
			request, err := i.descriptor.AdmitInput(value.Request)
			if err != nil {
				return fmt.Errorf("%w: request: %w", ErrInvalidExecutionState, err)
			}
			value.Request = request
		}
		return awaited.None(point, ErrInvalidExecutionState)
	})
	if err != nil {
		return nil, err
	}
	return &inputGateExecution{definition: i, state: value}, nil
}

// After publication the committed Wait owns the question. An empty state
// awaits its answer; an explicit JSON null is still a valid question.
type inputGateState struct {
	Request run.Payload `json:"request,omitzero"`
}

type inputGateExecution struct {
	definition *inputGateDefinition
	state      inputGateState
}

func (i *inputGateExecution) Snapshot() (run.ExecutionState, error) {
	return run.NewExecutionState(inputGateStateKind, i.state)
}

func (i *inputGateExecution) Step(ctx context.Context, turn run.Turn) (run.Transition, error) {
	if err := ctx.Err(); err != nil {
		return run.Transition{}, err
	}
	if i.state.Request.Valid() {
		if turn.Messages.Len() != 0 {
			return run.Transition{}, ErrInvalidProtocol
		}
		wait := i.definition.wait
		wait.Question = i.state.Request
		i.state.Request = run.Payload{}
		return run.Yield(0, nil, wait)
	}
	if turn.Messages.Len() != 1 {
		return run.Transition{}, ErrInvalidProtocol
	}
	answer, ok := turn.Messages.At(0).(run.Signal)
	if !ok || answer.Wait() != i.definition.wait.Key {
		return run.Transition{}, fmt.Errorf("%w: answer does not address input gate", ErrInvalidProtocol)
	}
	return run.Complete(1, answer.Payload())
}
