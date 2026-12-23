package operation

import (
	"context"
	"errors"
	"fmt"

	"github.com/Tangerg/scope/agent/run"
	"github.com/Tangerg/scope/core/invocation"
)

var (
	failureInputRejected = run.NewFailureClassification(run.FailureKindContract, "operation.input.rejected")
	failureNotExecuted   = run.NewFailureClassification(run.FailureKindExternal, "operation.not_executed")
	failureFailed        = run.NewFailureClassification(run.FailureKindExternal, "operation.failed")
)

type dispatcher[I, O any] struct {
	descriptor run.Descriptor
	perform    Func[I, O]
	readOnly   bool
}

func (d *dispatcher[I, O]) Dispatch(ctx context.Context, request run.EffectRequest, _ run.DeltaEmitter) (run.Settlement, error) {
	operand, _ := request.Operand().(run.Payload)
	input, err := operand.Decode[I]()
	if err != nil {
		return run.NewFailedSettlement(failureInputRejected.Failure(err.Error()), run.Payload{})
	}
	output, err := d.call(ctx, Request[I]{EffectID: request.ID(), Input: input})
	if err != nil {
		return d.settleError(ctx, err)
	}
	return run.NewSettlement(run.SettlementStatusSucceeded, output)
}

func (d *dispatcher[I, O]) call(ctx context.Context, request Request[I]) (run.Payload, error) {
	output, err := d.perform(ctx, request)
	if err != nil {
		return run.Payload{}, err
	}
	payload, err := run.EncodePayload(output)
	if err != nil {
		return run.Payload{}, fmt.Errorf("operation: encode output: %w", err)
	}
	return d.descriptor.AdmitOutput(payload)
}

func (d *dispatcher[I, O]) settleError(ctx context.Context, cause error) (run.Settlement, error) {
	if reportsWriterStop(ctx, cause) {
		return run.Settlement{}, cause
	}
	switch kind := invocation.ClassifyFailure(cause); {
	case kind == invocation.FailureNotExecuted:
		return run.NewFailedSettlement(failureNotExecuted.Failure(cause.Error()), run.Payload{})
	case kind == invocation.FailureFailed || d.readOnly:
		return run.NewFailedSettlement(failureFailed.Failure(cause.Error()), run.Payload{})
	default:
		return run.Settlement{}, cause
	}
}

func reportsWriterStop(ctx context.Context, cause error) bool {
	stopped := context.Cause(ctx)
	return errors.Is(stopped, run.ErrWriterStopped) && (errors.Is(cause, ctx.Err()) || errors.Is(cause, stopped))
}
