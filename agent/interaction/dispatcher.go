package interaction

import (
	"context"
	"errors"
	"fmt"

	"github.com/samber/lo"

	"github.com/Tangerg/scope/agent/run"
	"github.com/Tangerg/scope/core/chat"
	"github.com/Tangerg/scope/core/invocation"
	"github.com/Tangerg/scope/core/metering"
	"github.com/Tangerg/scope/core/tool"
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
	return &dispatcher{
		tools: config.Tools, model: config.Model, definition: definition, contextPreparer: config.ContextPreparer,
	}, nil
}

// configuration is everything declared about the Interaction that is not a
// callback: the Revision identifies those, and here only their presence counts.
func (d *dispatcher) configuration() any {
	type configuredDelegate struct {
		Contract tool.Definition
		Child    run.ChildBinding
	}
	delegates := make([]configuredDelegate, len(d.definition.delegates))
	for index, delegate := range d.definition.delegates {
		delegates[index] = configuredDelegate{Contract: delegate.definition, Child: delegate.child}
	}
	return struct {
		ContextPolicy, ContextPreparer, PreparationTrigger, CompletionValidator bool

		OutputFormat     *chat.OutputFormat `json:",omitzero"`
		MaxModelCalls    run.Quota
		MaxResponseBytes int
		MaxStreamBytes   int
		Tools            toolConfiguration
		Delegates        []configuredDelegate
	}{
		ContextPolicy:       d.definition.contextPolicy != nil,
		ContextPreparer:     d.definition.preparesContext,
		PreparationTrigger:  d.definition.preparationTrigger != nil,
		CompletionValidator: d.definition.completionValidator != nil,
		OutputFormat:        d.definition.output.format,
		MaxModelCalls:       d.definition.maxModelCalls,
		MaxResponseBytes:    d.definition.maxResponseBytes,
		MaxStreamBytes:      d.model.streamLimit(),
		Tools:               d.tools.configuration(),
		Delegates:           delegates,
	}
}

// Dispatch executes one validated Interaction protocol operation and returns an
// owner-defined settlement payload. An error means the external outcome
// is not provable; Runtime therefore records an unknown settlement instead of
// retrying the operation.
func (d *dispatcher) Dispatch(ctx context.Context, request run.EffectRequest, emit run.DeltaEmitter) (run.Settlement, error) {
	envelope, answer, err := decodeDispatch(request.Effect().Payload())
	if err != nil {
		return failedSettlement(err)
	}
	switch envelope.operation() {
	case operationPrepare:
		offered, ok := request.Operand().(modelRequest)
		if !ok {
			return failedSettlement(errOperandRequired)
		}
		return d.prepareContext(ctx, request, offered)
	case operationModelCall:
		sent, ok := request.Operand().(*chat.Request)
		if !ok {
			return failedSettlement(errOperandRequired)
		}
		ctx = context.WithValue(ctx, invocationKey{}, ModelInvocation{Effect: request, intent: envelope.ModelCall.ModelCallIntent, request: sent})
		return d.dispatchModel(ctx, sent, emit)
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

// Neither operation may repeat, so its operand always comes from the Step that
// declared it.
var errOperandRequired = errors.New("interaction: the effect has no conversation in this process")

func (d *dispatcher) dispatchModel(ctx context.Context, sent *chat.Request, emit run.DeltaEmitter) (run.Settlement, error) {
	ctx, usage := recordAuxiliary(ctx)
	response, cause := d.model.respond(ctx, sent.Clone(), emit)
	observed := observedWork{Response: response, Receipts: usage.receipts()}
	if response == nil && cause == nil {
		cause = errors.New("interaction: model outcome unknown: nil response")
	}
	if response != nil {
		if err := response.Validate(); err != nil {
			// A rejected generation leaves the call unknown. Middleware receipts
			// remain evidence even when the response cannot be recorded.
			cause = &invocation.Failure{Kind: invocation.FailureUnknown, Cause: fmt.Errorf("interaction: invalid model response: %w", errors.Join(cause, err))}
			observed.Response = nil
		}
	}
	if cause != nil {
		return d.definition.settleFailure(operationModelCall, cause, observed)
	}
	return d.definition.settle(resultEnvelope{ModelResult: response, Receipts: observed.Receipts})
}

func (d *dispatcher) prepareContext(ctx context.Context, request run.EffectRequest, offered modelRequest) (run.Settlement, error) {
	if d.contextPreparer == nil {
		return failedSettlement(ErrInvalidConfig)
	}
	ctx, usage := recordAuxiliary(ctx)
	preparation := ContextInvocation{Effect: request, offered: &offered, definition: d.definition}
	ctx = context.WithValue(ctx, invocationKey{}, preparation)
	prepared, cause := d.contextPreparer.PrepareContext(ctx, preparation)
	observed := observedWork{Receipts: usage.receipts()}
	if cause != nil {
		return d.definition.settleFailure(operationPrepare, cause, observed)
	}
	settled, err := d.settlePrepared(preparation, prepared, observed.Receipts)
	if err != nil {
		return d.definition.settleFailureAs(operationPrepare, FailureDispatchRejected, err, observed)
	}
	return settled, nil
}

func (d *dispatcher) settlePrepared(preparation ContextInvocation, prepared PreparedContext, receipts []metering.Receipt) (run.Settlement, error) {
	if _, err := preparation.admit(prepared); err != nil {
		return run.Settlement{}, err
	}
	return d.definition.settlePreparedContext(preparation.offered.context.Messages, prepared, receipts)
}

var _ run.Dispatcher = (*dispatcher)(nil)
