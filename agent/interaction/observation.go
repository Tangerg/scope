package interaction

import (
	"slices"

	"github.com/Tangerg/scope/agent/run"
	"github.com/Tangerg/scope/core/chat"
	"github.com/Tangerg/scope/core/metering"
	"github.com/Tangerg/scope/core/tool"
)

type modelUncertainty struct {
	Diagnostic string         `json:"diagnostic"`
	Response   *chat.Response `json:"response,omitzero"`
}

func (m modelUncertainty) validate() error {
	if !run.ValidDiagnostic(m.Diagnostic) {
		return ErrInvalidProtocol
	}
	if m.Response != nil {
		return m.Response.Validate()
	}
	return nil
}

type toolUncertainty struct {
	Diagnostic string       `json:"diagnostic"`
	Evidence   *tool.Output `json:"evidence,omitzero"`
}

func (t toolUncertainty) validate() error {
	if !run.ValidDiagnostic(t.Diagnostic) {
		return ErrInvalidProtocol
	}
	if t.Evidence != nil {
		return t.Evidence.Validate()
	}
	return nil
}

type dispatchUncertainty struct {
	Model       *modelUncertainty  `json:"model,omitzero"`
	Tool        *toolUncertainty   `json:"tool,omitzero"`
	Preparation string             `json:"preparation,omitzero"`
	Receipts    []metering.Receipt `json:"usage_receipts,omitzero"`
}

func (d dispatchUncertainty) diagnostic() (string, error) {
	if err := validateReceipts(d.Receipts); err != nil {
		return "", err
	}
	if d.Preparation != "" {
		if d.Model != nil || d.Tool != nil || !run.ValidDiagnostic(d.Preparation) {
			return "", ErrInvalidProtocol
		}
		return d.Preparation, nil
	}
	if (d.Model == nil) == (d.Tool == nil) {
		return "", ErrInvalidProtocol
	}
	if d.Model != nil {
		return d.Model.Diagnostic, d.Model.validate()
	}
	return d.Tool.Diagnostic, d.Tool.validate()
}

func (d dispatchUncertainty) modelSettlement() (ModelSettlement, error) {
	diagnostic, err := d.diagnostic()
	if err != nil {
		return ModelSettlement{}, err
	}
	if d.Model == nil {
		return ModelSettlement{}, ErrInvalidProtocol
	}
	return ModelSettlement{Outcome: ModelOutcomeUnknown, Failure: diagnostic, Response: d.Model.Response}, nil
}

func (d dispatchUncertainty) toolSettlement() (ToolSettlement, error) {
	diagnostic, err := d.diagnostic()
	if err != nil {
		return ToolSettlement{}, err
	}
	if d.Tool == nil {
		return ToolSettlement{}, ErrInvalidProtocol
	}
	return ToolSettlement{Outcome: ToolOutcomeUnknown, Failure: diagnostic, Evidence: d.Tool.Evidence}, nil
}

func (d dispatchUncertainty) settlement() (run.Settlement, error) {
	if _, err := d.diagnostic(); err != nil {
		return run.Settlement{}, err
	}
	payload, err := run.EncodePayload(d)
	if err != nil {
		return run.Settlement{}, err
	}
	return run.NewSettlement(run.SettlementStatusUnknown, payload)
}

// Sequence comes from the committed intent; observers must not reconstruct it
// from a filtered history or use a presentation ordinal as a child identity.
// Request is the request the call sends. AppliedSteerSignalIDs name the steer
// Signals whose messages this call carries first, and Annotation is what its
// context preparation committed for the Host, zero without one.
type ModelCallIntent struct {
	Sequence              uint64
	Request               *chat.Request
	AppliedSteerSignalIDs []run.SignalID
	Annotation            run.Payload
}

func ModelCallFromEffect(effect run.Effect) (ModelCallIntent, bool, error) {
	if effect.Target() != run.EffectTargetDispatcher {
		return ModelCallIntent{}, false, nil
	}
	envelope, err := decodeEffect(effect.Payload())
	if err != nil {
		return ModelCallIntent{}, false, err
	}
	if envelope.operation() != operationModelCall {
		return ModelCallIntent{}, false, nil
	}
	call := envelope.ModelCall
	return ModelCallIntent{
		Sequence: call.ModelCallSequence, Request: call.sentRequest(),
		AppliedSteerSignalIDs: slices.Clone(call.AppliedSteerSignalIDs), Annotation: call.Annotation,
	}, true, nil
}

// ToolCallIntent is the call a committed tool Effect dispatches.
// ContinuationOf is the Effect of the original call when this Effect resumes it
// with requested input, and zero for the original dispatch.
type ToolCallIntent struct {
	Call           chat.ToolCall
	ContinuationOf run.EffectID
}

func ToolCallFromEffect(effect run.Effect) (ToolCallIntent, bool, error) {
	if effect.Target() != run.EffectTargetDispatcher {
		return ToolCallIntent{}, false, nil
	}
	envelope, err := decodeEffect(effect.Payload())
	if err != nil {
		return ToolCallIntent{}, false, err
	}
	if envelope.operation() != operationToolCall {
		return ToolCallIntent{}, false, nil
	}
	intent := ToolCallIntent{Call: envelope.ToolCall.Call}
	if envelope.ToolCall.Resume != nil {
		intent.ContinuationOf = envelope.ToolCall.Resume.Reference
	}
	return intent, true, nil
}

// ModelSettlementFromRecord projects the committed settlement of a model call,
// including one the runtime left Unknown because Dispatch returned an error.
// [HistoryProjection.SettledResults] admits completed outputs against a bound Program.
func ModelSettlementFromRecord(record run.EffectSettled) (ModelSettlement, error) {
	if diagnostic, recorded, err := runtimeUncertainty(record); recorded || err != nil {
		return ModelSettlement{Outcome: ModelOutcomeUnknown, Failure: diagnostic}, err
	}
	outcome := record.Outcome
	switch outcome.Status() {
	case run.SettlementStatusUnknown:
		evidence, err := outcome.Payload().Decode[dispatchUncertainty]()
		if err != nil {
			return ModelSettlement{}, err
		}
		return evidence.modelSettlement()
	case run.SettlementStatusFailed:
		evidence, err := operationModelCall.failedEvidence(outcome)
		if err != nil {
			return ModelSettlement{}, err
		}
		failure, _ := outcome.Failure()
		result := ModelSettlement{Outcome: ModelOutcomeFailed, Failure: failure.Message(), Response: evidence.Response}
		if failure.Classification() == FailureModelNotExecuted {
			result.Outcome = ModelOutcomeNotExecuted
		}
		return result, nil
	default:
		envelope, err := operationModelCall.decodeResult(outcome.Payload())
		if err != nil {
			return ModelSettlement{}, err
		}
		return ModelSettlement{Outcome: ModelOutcomeSucceeded, Response: envelope.ModelResult.Response}, nil
	}
}

// ToolSettlementFromRecord projects the committed settlement of call,
// including one the runtime left Unknown because Dispatch returned an error.
// [HistoryProjection.SettledResults] admits completed outputs against a bound Program.
func ToolSettlementFromRecord(call chat.ToolCall, record run.EffectSettled) (ToolSettlement, error) {
	if call.Validate() != nil {
		return ToolSettlement{}, ErrInvalidProtocol
	}
	if diagnostic, recorded, err := runtimeUncertainty(record); recorded || err != nil {
		return ToolSettlement{Outcome: ToolOutcomeUnknown, Failure: diagnostic}, err
	}
	outcome := record.Outcome
	if failure, failed := outcome.Failure(); failed {
		if _, err := operationToolCall.failedEvidence(outcome); err != nil {
			return ToolSettlement{}, err
		}
		return ToolSettlement{Outcome: ToolOutcomeDispatchFailed, Failure: failure.Message()}, nil
	}
	if outcome.Status() == run.SettlementStatusUnknown {
		evidence, err := outcome.Payload().Decode[dispatchUncertainty]()
		if err != nil {
			return ToolSettlement{}, err
		}
		return evidence.toolSettlement()
	}

	envelope, err := operationToolCall.decodeResult(outcome.Payload())
	if err != nil {
		return ToolSettlement{}, err
	}
	if envelope.ToolResult.InputRequest != nil {
		return ToolSettlement{Outcome: ToolOutcomeInputRequired}, nil
	}
	completion := envelope.ToolResult.Completion
	return ToolSettlement{Outcome: ToolOutcome(completion.Disposition), Result: new(completion.toolResult(call))}, nil
}

// runtimeUncertainty reads the diagnostic of a settlement the runtime itself
// recorded as Unknown: Dispatch returned an error, so the record carries a
// runtime Failure and a null outcome payload instead of dispatcher evidence.
func runtimeUncertainty(record run.EffectSettled) (string, bool, error) {
	if !record.Outcome.ValidWithRuntimeFailure(record.Failure) {
		return "", false, ErrInvalidProtocol
	}
	if record.Failure == nil {
		return "", false, nil
	}
	return record.Failure.Message(), true, nil
}
