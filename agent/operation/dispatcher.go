package operation

import (
	"context"
	"errors"
	"fmt"

	"github.com/Tangerg/scope/agent/internal/strategy/stepfail"
	"github.com/Tangerg/scope/agent/run"
	"github.com/Tangerg/scope/core/invocation"
)

const (
	failureCodeInputRejected = "operation.input.rejected"
	failureCodeNotExecuted   = "operation.not_executed"
	failureCodeFailed        = "operation.failed"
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
		return stepfail.Settlement(run.FailureKindContract, failureCodeInputRejected, err.Error())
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

// settleError leaves the outcome Unknown unless the error settles it. An error
// that only reports the stopping local writer never does, even for a call
// without side effects: recovery makes the call again.
func (d *dispatcher[I, O]) settleError(ctx context.Context, cause error) (run.Settlement, error) {
	if stopped := context.Cause(ctx); errors.Is(stopped, run.ErrWriterStopped) &&
		(errors.Is(cause, ctx.Err()) || errors.Is(cause, stopped)) {
		return run.Settlement{}, cause
	}
	switch kind := invocation.ClassifyFailure(cause); {
	case kind == invocation.FailureNotExecuted:
		return stepfail.Settlement(run.FailureKindExternal, failureCodeNotExecuted, cause.Error())
	case kind == invocation.FailureFailed || d.readOnly:
		return stepfail.Settlement(run.FailureKindExternal, failureCodeFailed, cause.Error())
	default:
		return run.Settlement{}, cause
	}
}
