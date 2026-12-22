package planning

import (
	"context"
	"errors"
	"fmt"

	"github.com/Tangerg/scope/agent/internal/strategy/stepfail"
	"github.com/Tangerg/scope/agent/run"
)

// Executor slots use the definition's immutable action index; a separate name
// registry could bind different authority and execution to the same Action.
// Concurrent processes require concurrency-safe host implementations.
type dispatcher struct {
	definition *definition
	sensor     Sensor
	executors  []ActionExecutor
}

// Dispatch executes the request the Execution holds for this Effect. Sensor
// errors other than local writer interruption and valid ActionResult failures
// are definite failed settlements; an ActionExecutor error leaves the Effect
// outcome unknown. The Runtime enforces the capabilities Policy declares for
// each Action before dispatch.
func (d *dispatcher) Dispatch(
	ctx context.Context,
	request run.EffectRequest,
	_ run.DeltaEmitter,
) (run.Settlement, error) {
	switch operation := request.Operand().(type) {
	case SenseRequest:
		return d.sense(ctx, operation)
	case ActionRequest:
		return d.execute(ctx, operation)
	default:
		return planningFailureSettlement(errOperandRequired)
	}
}

var errOperandRequired = fmt.Errorf("%w: the Effect has no request in this process", ErrInvalidProtocol)

func (d *dispatcher) sense(ctx context.Context, request SenseRequest) (run.Settlement, error) {
	state, senseErr := d.sensor.Sense(ctx, request)
	cause := context.Cause(ctx)
	if errors.Is(cause, run.ErrWriterStopped) && (errors.Is(senseErr, ctx.Err()) || errors.Is(senseErr, cause)) {
		return run.Settlement{}, fmt.Errorf("planning: sense: %w", senseErr)
	}
	settlement, err := senseSettlement(state, senseErr)
	if err != nil {
		return planningFailureSettlement(err)
	}
	return settlement, nil
}

func (d *dispatcher) execute(ctx context.Context, request ActionRequest) (run.Settlement, error) {
	// The Execution that built the request admitted its Action against this definition.
	executor := d.executors[d.definition.bindingsByName[request.ActionName]]
	result, err := executor.Execute(ctx, request)
	if err != nil {
		return run.Settlement{}, fmt.Errorf("planning: execute Action %q: %w", request.ActionName, err)
	}
	if !result.Valid() {
		return run.Settlement{}, fmt.Errorf("planning: Action %q returned an invalid result", request.ActionName)
	}
	return NewActionSettlement(result)
}

var _ run.Dispatcher = (*dispatcher)(nil)

func planningFailureSettlement(cause error) (run.Settlement, error) {
	return stepfail.Settlement(run.FailureKindContract, failureCodePlanningDispatchRejected, cause.Error())
}
