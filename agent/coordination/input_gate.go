package coordination

import (
	"context"
	"fmt"

	"github.com/Tangerg/scope/agent/internal/strategy/awaited"
	"github.com/Tangerg/scope/agent/internal/strategy/restore"
	"github.com/Tangerg/scope/agent/run"
	"github.com/Tangerg/scope/jsonschema"
)

const (
	inputGateStateKind = "coordination.input_gate"
	inputGateWaitKey   = "coordination.input"
)

// InputGateConfig declares one question and the answer it admits.
type InputGateConfig struct {
	Name        string
	Description string
	// RequestSchema and AnswerSchema state the contract of a port whose type is
	// run.Payload. Any other port type already declares its schema.
	RequestSchema  jsonschema.Schema
	AnswerSchema   jsonschema.Schema
	MaxAnswerBytes int
}

// CompileInputGate returns the Program that publishes its input as one local
// Wait and completes with the admitted answer. A new question needs a new gate
// process.
func CompileInputGate[Q, A any](build run.Build, config InputGateConfig) (run.Program[Q, A], error) {
	var zero run.Program[Q, A]
	question, err := portSchema[Q](config.RequestSchema)
	if err != nil {
		return zero, err
	}
	answer, err := portSchema[A](config.AnswerSchema)
	if err != nil {
		return zero, err
	}
	key, err := run.ParseWaitKey(inputGateWaitKey)
	if err != nil {
		return zero, err
	}
	wait := run.Wait{Key: key, AnswerSchema: answer, MaxAnswerBytes: config.MaxAnswerBytes}
	if !wait.Valid() {
		return zero, fmt.Errorf("%w: MaxAnswerBytes must be within the payload limit", ErrInvalidConfig)
	}
	descriptor, err := run.NewDescriptor(run.DescriptorConfig{Name: config.Name, Description: config.Description, InputSchema: question, OutputSchema: answer})
	if err != nil {
		return zero, err
	}
	return build.Bind[Q, A](run.BindingConfig{
		Definition:    &inputGateDefinition{descriptor: descriptor, wait: wait},
		Configuration: struct{ MaxAnswerBytes int }{config.MaxAnswerBytes},
	})
}

func portSchema[T any](declared jsonschema.Schema) (jsonschema.Schema, error) {
	if declared.Valid() {
		return declared, nil
	}
	return jsonschema.For[T]()
}

type inputGateDefinition struct {
	descriptor run.Descriptor
	wait       run.Wait
}

func (i *inputGateDefinition) Descriptor() run.Descriptor { return i.descriptor }

func (i *inputGateDefinition) Start(input run.Payload) (run.Execution, error) {
	return &inputGateExecution{definition: i, question: input}, nil
}

func (i *inputGateDefinition) Restore(ctx context.Context, point run.RestorePoint) (run.Execution, error) {
	if _, err := restore.Decode(ctx, point.State, inputGateStateKind, ErrInvalidExecutionState, func(context.Context, *inputGateState) error {
		return awaited.None(point, ErrInvalidExecutionState)
	}); err != nil {
		return nil, err
	}
	return &inputGateExecution{definition: i, question: point.Input}, nil
}

// inputGateState is empty: a gate that has stepped awaits the answer to the
// Wait it published.
type inputGateState struct{}

type inputGateExecution struct {
	definition *inputGateDefinition
	question   run.Payload
}

func (i *inputGateExecution) Snapshot() (run.ExecutionState, error) {
	return run.NewExecutionState(inputGateStateKind, inputGateState{})
}

func (i *inputGateExecution) Step(ctx context.Context, turn run.Turn) (run.Transition, error) {
	if err := ctx.Err(); err != nil {
		return run.Transition{}, err
	}
	if turn.Step == 1 {
		if turn.Messages.Len() != 0 {
			return run.Transition{}, ErrInvalidProtocol
		}
		wait := i.definition.wait
		wait.Question = i.question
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
