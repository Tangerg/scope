package interaction

import (
	"context"
	"errors"
	"fmt"

	"github.com/Tangerg/scope/core/invocation"

	"github.com/samber/lo"

	"github.com/Tangerg/scope/agent/run"
	"github.com/Tangerg/scope/core/chat"
)

// dispatcher executes the effects emitted by an Interaction Execution. It is
// immutable after construction and may serve Processes concurrently when the
// supplied model capability supports concurrent use.
type dispatcher struct {
	tools ToolSet
	model ModelSource
	// definition owns the Tool manifest and Delegates the model may call.
	definition      *definition
	contextPreparer ContextPreparer
}

// newDispatcher takes the executable half of config; definition already holds
// its declarations.
func newDispatcher(definition *definition, config Config) (*dispatcher, error) {
	if lo.IsNil(config.Model) {
		return nil, fmt.Errorf("%w: Model is required", ErrInvalidConfig)
	}
	if err := config.Model.validate(); err != nil {
		return nil, err
	}
	if discovery := definition.tools.discovery; discovery != nil && !config.Model.supportsDiscovery(discovery.Mode) {
		return nil, fmt.Errorf("%w: %w: model binding does not support %s tool discovery", ErrInvalidConfig, errors.ErrUnsupported, discovery.Mode)
	}
	dispatcher := &dispatcher{
		tools: config.Tools,
		model: config.Model, contextPreparer: config.ContextPreparer,

		definition: definition,
	}
	return dispatcher, nil
}

// Dispatch executes one validated Interaction protocol operation and returns an
// owner-defined settlement payload. An error means the external outcome
// is not provable; Runtime therefore records an unknown settlement instead of
// retrying the operation.
func (d *dispatcher) Dispatch(
	ctx context.Context,
	request run.EffectRequest,
	emit run.DeltaEmitter,
) (run.Settlement, error) {
	envelope, answer, err := decodeDispatch(request.Effect().Payload())
	if err != nil {
		return failedSettlement(err)
	}
	switch envelope.operation() {
	case operationPrepare:
		return d.prepareContext(ctx, request, envelope.Preparation)
	case operationModelCall:
		ctx = context.WithValue(ctx, invocationKey{}, ModelInvocation{Effect: request, call: envelope.ModelCall})
		return d.dispatchModel(ctx, envelope.ModelCall, emit)
	case operationToolCall:
		if !d.tools.Valid() {
			return failedSettlement(ErrInvalidToolSet)
		}
		invocation, err := newToolInvocation(request, *envelope.ToolCall)
		if err != nil {
			return failedSettlement(err)
		}
		ctx = context.WithValue(ctx, invocationKey{}, invocation)
		return d.tools.execute(ctx, invocation, answer, emit)
	default:
		return failedSettlement(errors.New("interaction: unsupported dispatcher operation"))
	}
}

func (d *dispatcher) dispatchModel(ctx context.Context, call *ModelCallIntent, emit run.DeltaEmitter) (run.Settlement, error) {
	ctx, usage := recordAuxiliary(ctx)
	response, cause := d.model.respond(ctx, call.Request.Clone(), emit)
	if response == nil && cause == nil {
		cause = errors.New("interaction: model outcome unknown: nil response")
	}
	receipts := usage.receipts()
	result, err := d.definition.settleModelResponse(response, cause, receipts)
	if errors.Is(err, chat.ErrInvalidResponse) {
		// A rejected generation leaves the call unknown. Middleware receipts
		// remain evidence even when the response cannot be recorded.
		cause = &invocation.Failure{Kind: invocation.FailureUnknown, Cause: fmt.Errorf("interaction: invalid model response: %w", errors.Join(cause, err))}
		result, err = d.definition.settleModelResponse(nil, cause, receipts)
	}
	if err != nil {
		return run.Settlement{}, errors.Join(err, cause)
	}
	return result, nil
}

func (d *dispatcher) prepareContext(ctx context.Context, req run.EffectRequest, call *modelRequest) (run.Settlement, error) {
	if d.contextPreparer == nil {
		return failedSettlement(ErrInvalidConfig)
	}
	if err := call.Request.indexTools(d.definition.tools); err != nil {
		return failedSettlement(err)
	}
	ctx, usage := recordAuxiliary(ctx)
	preparation := ContextInvocation{Effect: req, preparation: call, definition: d.definition}
	ctx = context.WithValue(ctx, invocationKey{}, preparation)
	prepared, cause := d.contextPreparer.PrepareContext(ctx, preparation)
	evidence := failureEvidence{Receipts: usage.receipts()}
	cause = evidence.reconcile(cause)
	var result run.Settlement
	var err error
	if cause == nil {
		result, err = d.definition.settlePreparedContext(call, prepared, evidence.Receipts)
		if err == nil {
			return result, nil
		}
		cause = err
		result, err = evidence.settlement(FailureDispatchRejected, cause.Error())
	} else if invocation.ClassifyFailure(cause) != invocation.FailureUnknown {
		result, err = evidence.settlement(FailureContextRejected, cause.Error())
	} else if len(evidence.Receipts) > 0 {
		result, err = (dispatchUncertainty{Preparation: run.NormalizeDiagnostic(cause.Error()), Receipts: evidence.Receipts}).settlement()
	} else {
		return run.Settlement{}, cause
	}
	if err == nil {
		err = d.definition.validateSettlementSize(operationPrepare, result)
	}
	if err != nil {
		return run.Settlement{}, errors.Join(err, cause)
	}
	return result, nil
}

var _ run.Dispatcher = (*dispatcher)(nil)
