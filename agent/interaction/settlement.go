package interaction

import (
	"context"
	"errors"
	"fmt"

	"github.com/Tangerg/scope/agent/run"
	"github.com/Tangerg/scope/core/chat"
	"github.com/Tangerg/scope/core/invocation"
	"github.com/Tangerg/scope/core/metering"
	"github.com/Tangerg/scope/core/tool"
)

type resultEnvelope struct {
	Prepared    *preparedRecord     `json:"prepared_context,omitzero"`
	ModelResult *chat.Response      `json:"model_result,omitzero"`
	ToolResult  *toolDispatchResult `json:"tool_result,omitzero"`
	Receipts    []metering.Receipt  `json:"usage_receipts,omitzero"`
}

func (r resultEnvelope) operation() operation {
	return operationSet{prepare: r.Prepared != nil, modelCall: r.ModelResult != nil, toolCall: r.ToolResult != nil}.sole()
}

func (r resultEnvelope) validate() error {
	if err := validateReceiptOrder(r.Receipts); err != nil {
		return err
	}
	switch r.operation() {
	case operationPrepare, operationModelCall:
		return nil
	case operationToolCall:
		return r.ToolResult.validate()
	default:
		return fmt.Errorf("%w: result requires exactly one operation outcome", ErrInvalidProtocol)
	}
}

func (r resultEnvelope) settlement() (run.Settlement, error) {
	if err := r.validate(); err != nil {
		return run.Settlement{}, err
	}
	payload, err := run.EncodePayload(r)
	if err != nil {
		return run.Settlement{}, fmt.Errorf("%w: encode result: %w", ErrInvalidProtocol, err)
	}
	return run.NewSettlement(run.SettlementStatusSucceeded, payload)
}

type observedWork struct {
	Response *chat.Response     `json:"response,omitzero"`
	Evidence *tool.Output       `json:"evidence,omitzero"`
	Receipts []metering.Receipt `json:"usage_receipts,omitzero"`
}

func (o observedWork) empty() bool {
	return o.Response == nil && o.Evidence == nil && len(o.Receipts) == 0
}

func (o observedWork) confirmsExecution() bool {
	if o.Response != nil || o.Evidence != nil {
		return true
	}
	for _, receipt := range o.Receipts {
		if known, _ := receipt.Counts.Total(); known > 0 {
			return true
		}
	}
	return false
}

type uncertainty struct {
	Operation  operation `json:"operation"`
	Diagnostic string    `json:"diagnostic"`
	observedWork
}

type attempt struct {
	observedWork
	result     resultEnvelope
	failure    run.Failure
	diagnostic string
}

func (a attempt) modelOutcome() ModelOutcome {
	switch {
	case a.result.ModelResult != nil:
		return ModelOutcomeSucceeded
	case !a.failure.Valid():
		return ModelOutcomeUnknown
	case a.failure.Classification() == FailureModelNotExecuted:
		return ModelOutcomeNotExecuted
	default:
		return ModelOutcomeFailed
	}
}

func (a attempt) modelSettlement() ModelSettlement {
	return ModelSettlement{Outcome: a.modelOutcome(), Response: a.Response, Diagnostic: a.diagnostic, Receipts: a.Receipts}
}

func (a attempt) toolOutcome() ToolOutcome {
	switch result := a.result.ToolResult; {
	case a.failure.Valid():
		return ToolOutcomeDispatchFailed
	case result == nil:
		return ToolOutcomeUnknown
	case result.Completion == nil:
		return ToolOutcomeInputRequired
	default:
		return ToolOutcome(result.Completion.Disposition)
	}
}

func (a attempt) completion() *toolCallResult {
	if a.result.ToolResult == nil {
		return nil
	}
	return a.result.ToolResult.Completion
}

func (a attempt) toolSettlement(call chat.ToolCall) ToolSettlement {
	settlement := ToolSettlement{Outcome: a.toolOutcome(), Diagnostic: a.diagnostic, Evidence: a.Evidence, Receipts: a.Receipts}
	if completion := a.completion(); completion != nil {
		settlement.Result = new(completion.toolResult(call))
	}
	return settlement
}

func (o operation) admit(class run.FailureClassification, observed observedWork) error {
	modelClass := class == FailureModelFailed || class == FailureModelNotExecuted
	switch {
	case modelClass && o != operationModelCall,
		observed.Evidence != nil && o != operationToolCall,
		observed.Response != nil && (o != operationModelCall || class.Valid() && class != FailureModelFailed),
		class == FailureModelNotExecuted && observed.confirmsExecution():
		return ErrInvalidProtocol
	default:
		return validateReceiptOrder(observed.Receipts)
	}
}

func (o operation) classify(ctx context.Context, cause error) run.FailureClassification {
	kind := invocation.ClassifyFailure(cause)
	switch {
	case kind == invocation.FailureUnknown || o == operationToolCall || run.IsWriterStop(ctx, cause):
		return run.FailureClassification{}
	case o == operationPrepare:
		return FailureContextRejected
	case kind == invocation.FailureNotExecuted:
		return FailureModelNotExecuted
	default:
		return FailureModelFailed
	}
}

func (o operation) settleFailure(class run.FailureClassification, cause error, observed observedWork) (run.Settlement, error) {
	if !class.Valid() && observed.empty() {
		return run.Settlement{}, cause
	}
	settled, err := o.encodeFailure(class, cause, observed)
	if err != nil {
		return run.Settlement{}, errors.Join(err, cause)
	}
	return settled, nil
}

func (o operation) encodeFailure(class run.FailureClassification, cause error, observed observedWork) (run.Settlement, error) {
	if err := o.admit(class, observed); err != nil {
		return run.Settlement{}, err
	}
	if !class.Valid() {
		payload, err := run.EncodePayload(uncertainty{Operation: o, Diagnostic: run.NormalizeDiagnostic(cause.Error()), observedWork: observed})
		if err != nil {
			return run.Settlement{}, err
		}
		return run.NewSettlement(run.SettlementStatusUnknown, payload)
	}
	var details run.Payload
	if !observed.empty() {
		var err error
		if details, err = run.EncodePayload(observed); err != nil {
			return run.Settlement{}, err
		}
	}
	return run.NewFailedSettlement(class.Failure(cause.Error()), details)
}

func (o operation) read(settled run.Settlement) (attempt, error) {
	switch settled.Status() {
	case run.SettlementStatusSucceeded:
		result, err := o.readResult(settled.Payload())
		return attempt{result: result, observedWork: observedWork{Response: result.ModelResult, Receipts: result.Receipts}}, err
	case run.SettlementStatusFailed:
		return o.readFailure(settled)
	case run.SettlementStatusUnknown:
		return o.readUnknown(settled)
	default:
		return attempt{}, ErrInvalidProtocol
	}
}

func (o operation) readResult(payload run.Payload) (resultEnvelope, error) {
	result, err := payload.Decode[resultEnvelope]()
	if err != nil {
		return resultEnvelope{}, fmt.Errorf("%w: decode result: %w", ErrInvalidProtocol, err)
	}
	if err := result.validate(); err != nil {
		return resultEnvelope{}, err
	}
	if actual := result.operation(); actual != o {
		return resultEnvelope{}, fmt.Errorf("%w: got a %q result for %q", ErrInvalidProtocol, actual, o)
	}
	return result, nil
}

func (o operation) readFailure(settled run.Settlement) (attempt, error) {
	failure, _ := settled.Failure()
	var observed observedWork
	if settled.Payload().Valid() {
		var err error
		if observed, err = settled.Payload().Decode[observedWork](); err != nil {
			return attempt{}, err
		}
		if observed.empty() {
			return attempt{}, ErrInvalidProtocol
		}
	}
	if err := o.admit(failure.Classification(), observed); err != nil {
		return attempt{}, err
	}
	return attempt{failure: failure, diagnostic: failure.Message(), observedWork: observed}, nil
}

func (o operation) readUnknown(settled run.Settlement) (attempt, error) {
	if cause, interrupted := settled.Interruption(); interrupted {
		return attempt{diagnostic: cause.Message()}, nil
	}
	unknown, err := settled.Payload().Decode[uncertainty]()
	if err != nil {
		return attempt{}, err
	}
	if unknown.Operation != o || unknown.empty() || !run.ValidDiagnostic(unknown.Diagnostic) {
		return attempt{}, ErrInvalidProtocol
	}
	if err := o.admit(run.FailureClassification{}, unknown.observedWork); err != nil {
		return attempt{}, err
	}
	return attempt{diagnostic: unknown.Diagnostic, observedWork: unknown.observedWork}, nil
}

func failedSettlement(cause error) (run.Settlement, error) {
	return run.NewFailedSettlement(FailureDispatchRejected.Failure(cause.Error()), run.Payload{})
}
