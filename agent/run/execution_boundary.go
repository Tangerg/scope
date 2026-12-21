package run

import (
	"context"
	"errors"
	"fmt"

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

func stepExecution(ctx context.Context, execution Execution, turn Turn) (Transition, error) {
	return invokeCallback("Execution.Step", func() (Transition, error) {
		return execution.Step(ctx, turn)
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
