package run

import (
	"context"
	"errors"
	"fmt"
	"iter"

	"github.com/samber/lo"
)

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
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	execution, err := invokeCallback("Definition.Restore", func() (Execution, error) {
		return definition.Restore(restoreContext{Context: ctx}, point)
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
		return execution.Step(ctx, turn)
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

func captureExecution(execution Execution) (ExecutionState, error) {
	state, err := invokeCallback("Execution.Snapshot", execution.Snapshot)
	if err == nil && !state.Valid() {
		return ExecutionState{}, ErrInvalidExecutionState
	}
	return state, err
}

func initializeExecution(
	ctx context.Context,
	definition Definition,
	input Payload,
) (Execution, Failure, error) {
	if err := ctx.Err(); err != nil {
		return nil, Failure{}, err
	}
	execution, err := startExecution(definition, input)
	if err != nil {
		failure := newRuntimeFailure(failureRuntimeProcessStartFailed, err)
		return nil, failure, fmt.Errorf("start Execution: %w", err)
	}
	state, err := captureExecution(execution)
	if err != nil {
		failure := newRuntimeFailure(failureRuntimeProcessSnapshotFailed, err)
		return nil, failure, fmt.Errorf("capture initial Execution state: %w", err)
	}
	restored, err := restoreExecution(ctx, definition, RestorePoint{State: state})
	if err != nil {
		failure := newRuntimeFailure(failureRuntimeProcessSnapshotUnrestorable, err)
		return nil, failure, fmt.Errorf("validate initial Execution state: %w", err)
	}
	return restored, Failure{}, nil
}
