package run

import (
	"context"
	"errors"
	"fmt"
	"iter"

	"github.com/samber/lo"
)

// pureContext keeps Host values from becoming inputs no record holds, while
// cancellation and deadlines still belong to the calling operation. A Step and a
// restore must be reproducible, so neither sees more of its caller than this.
type pureContext struct{ context.Context }

func (pureContext) Value(any) any { return nil }

func startExecution(definition Definition, input Payload) (Execution, error) {
	execution, err := invokeCallback("Definition.Start", func() (Execution, error) {
		return definition.Start(input)
	})
	if err == nil && lo.IsNil(execution) {
		return nil, errors.New("definition.Start returned nil execution")
	}
	return execution, err
}

func restoreExecution(ctx context.Context, definition Definition, point RestorePoint) (Execution, error) {
	execution, err := invokeCallback("Definition.Restore", func() (Execution, error) {
		return definition.Restore(pureContext{ctx}, point)
	})
	if err == nil && lo.IsNil(execution) {
		return nil, errors.New("definition.Restore returned nil execution")
	}
	return execution, err
}

// The operands belong to the Step that declares their Effects, so a source
// that fails rejects the Step before anything commits.
func stepExecution(ctx context.Context, execution Execution, turn Turn) (Transition, effectOperands, error) {
	transition, err := invokeCallback("Execution.Step", func() (Transition, error) {
		return execution.Step(pureContext{ctx}, turn)
	})
	if err != nil {
		return Transition{}, nil, err
	}
	operands, err := operandsOf(execution, Stepped{Process: turn.Process, Step: turn.Step, Transition: transition}.Intents())
	return transition, operands, err
}

type effectOperands map[EffectPosition]any

func operandsOf(execution Execution, intents iter.Seq[EffectIntent]) (effectOperands, error) {
	source, ok := execution.(OperandSource)
	if !ok {
		return nil, nil
	}
	return invokeCallback("Execution.Operand", func() (effectOperands, error) {
		operands := make(effectOperands)
		for intent := range intents {
			if intent.Effect.Target() != EffectTargetDispatcher {
				continue
			}
			if operand := source.Operand(intent.ID); operand != nil {
				operands[intent.ID.Position()] = operand
			}
		}
		return operands, nil
	})
}

func snapshotExecution(execution Execution) (ExecutionState, error) {
	state, err := invokeCallback("Execution.Snapshot", execution.Snapshot)
	if err == nil && !state.Valid() {
		return ExecutionState{}, fmt.Errorf("%w: Snapshot returned none", ErrInvalidExecutionState)
	}
	return state, err
}
