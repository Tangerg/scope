package interaction

import (
	"fmt"

	"github.com/Tangerg/scope/agent/run"
	"github.com/Tangerg/scope/core/chat"
	"github.com/Tangerg/scope/core/metering"
	"github.com/Tangerg/scope/core/tool"
)

// dispatchUncertainty is what an unknown settlement still proves: why the
// operation has no outcome, and the work observed before that.
type dispatchUncertainty struct {
	Operation  operation          `json:"operation"`
	Diagnostic string             `json:"diagnostic"`
	Response   *chat.Response     `json:"response,omitzero"`
	Evidence   *tool.Output       `json:"evidence,omitzero"`
	Receipts   []metering.Receipt `json:"usage_receipts,omitzero"`
}

func (d dispatchUncertainty) validate() error {
	if !run.ValidDiagnostic(d.Diagnostic) ||
		d.Response != nil && d.Operation != operationModelCall || d.Evidence != nil && d.Operation != operationToolCall {
		return ErrInvalidProtocol
	}
	return validateReceiptOrder(d.Receipts)
}

func (d dispatchUncertainty) settlement() (run.Settlement, error) {
	if err := d.validate(); err != nil {
		return run.Settlement{}, err
	}
	payload, err := run.EncodePayload(d)
	if err != nil {
		return run.Settlement{}, err
	}
	return run.NewSettlement(run.SettlementStatusUnknown, payload)
}

// DispatchIntent describes the declared operation of an Interaction dispatcher
// Effect. DecodeDispatchIntent returns a PreparationIntent, ModelCallIntent,
// or ToolCallIntent, each detached from the committed effect.
type DispatchIntent interface{ dispatchIntent() }

// PreparationIntent identifies the model call a context preparation serves.
type PreparationIntent struct{ Sequence uint64 }

func (PreparationIntent) dispatchIntent() {}

// ModelCallIntent identifies one model call. The committed sequence
// preserves child identity even in a filtered history. PreparedBy identifies
// the preparation within the same process, or is zero if none was applied.
// AppliedSteerSignalIDs identify the signals whose messages the call carries
// first. Annotation is the context preparer's committed note for the host.
// [ModelRequests] rebuilds the request from the history.
type ModelCallIntent struct {
	Sequence              uint64             `json:"model_call_sequence"`
	PreparedBy            run.EffectPosition `json:"prepared_by,omitzero"`
	AppliedSteerSignalIDs []run.SignalID     `json:"applied_steer_signal_ids,omitempty"`
	Annotation            run.Payload        `json:"annotation,omitzero"`
}

func (ModelCallIntent) dispatchIntent() {}

func (m ModelCallIntent) validate() error {
	if m.Sequence == 0 {
		return fmt.Errorf("%w: model call sequence is zero", ErrInvalidProtocol)
	}
	if !m.Annotation.IsZero() && !m.PreparedBy.Valid() {
		return fmt.Errorf("%w: model annotation without a preparation", ErrInvalidProtocol)
	}
	if len(m.AppliedSteerSignalIDs) > 0 {
		if err := validateSteerSignalIDs(m.AppliedSteerSignalIDs); err != nil {
			return fmt.Errorf("%w: model call applied steer SignalIDs: %w", ErrInvalidProtocol, err)
		}
	}
	return nil
}

// ToolCallIntent is the call a committed tool Effect dispatches.
// ContinuationOf is the Effect of the original call when this Effect resumes it
// with requested input, and zero for the original dispatch.
type ToolCallIntent struct {
	Call           chat.ToolCall
	ContinuationOf run.EffectID
}

func (ToolCallIntent) dispatchIntent() {}

// DecodeDispatchIntent decodes the one declared operation. Framework effects
// do not use this protocol and return a nil intent.
func DecodeDispatchIntent(effect run.Effect) (DispatchIntent, error) {
	if effect.Target() != run.EffectTargetDispatcher {
		return nil, nil
	}
	envelope, err := decodeEffect(effect.Payload())
	if err != nil {
		return nil, err
	}
	switch {
	case envelope.ModelCall != nil:
		return envelope.ModelCall.ModelCallIntent, nil
	case envelope.ToolCall != nil:
		call := envelope.ToolCall
		intent := ToolCallIntent{Call: call.Call}
		if call.Resume != nil {
			intent.ContinuationOf = call.Resume.Reference
		}
		return intent, nil
	default:
		return PreparationIntent{Sequence: envelope.Preparation.Sequence}, nil
	}
}

// DecodeModelSettlement projects a committed model outcome, including an
// interruption that supplied no dispatcher evidence.
func DecodeModelSettlement(outcome run.Settlement) (ModelSettlement, error) {
	switch outcome.Status() {
	case run.SettlementStatusUnknown:
		evidence, err := operationModelCall.uncertainty(outcome)
		if err != nil {
			return ModelSettlement{}, err
		}
		return ModelSettlement{Outcome: ModelOutcomeUnknown, Failure: evidence.Diagnostic, Response: evidence.Response, Receipts: evidence.Receipts}, nil
	case run.SettlementStatusFailed:
		evidence, err := operationModelCall.failedEvidence(outcome)
		if err != nil {
			return ModelSettlement{}, err
		}
		failure, _ := outcome.Failure()
		return ModelSettlement{
			Outcome: failedModelOutcome(failure), Failure: failure.Message(),
			Response: evidence.Response, Receipts: evidence.Receipts,
		}, nil
	case run.SettlementStatusSucceeded:
		envelope, err := operationModelCall.decodeResult(outcome.Payload())
		if err != nil {
			return ModelSettlement{}, err
		}
		return ModelSettlement{Outcome: ModelOutcomeSucceeded, Response: envelope.ModelResult, Receipts: envelope.Receipts}, nil
	}
	return ModelSettlement{}, ErrInvalidProtocol
}

// DecodeToolSettlement projects the committed outcome for call.
// [HistoryProjector.Project] admits completed outputs against a bound Program.
func DecodeToolSettlement(call chat.ToolCall, outcome run.Settlement) (ToolSettlement, error) {
	if call.Validate() != nil {
		return ToolSettlement{}, ErrInvalidProtocol
	}
	switch outcome.Status() {
	case run.SettlementStatusUnknown:
		evidence, err := operationToolCall.uncertainty(outcome)
		if err != nil {
			return ToolSettlement{}, err
		}
		return ToolSettlement{Outcome: ToolOutcomeUnknown, Failure: evidence.Diagnostic, Evidence: evidence.Evidence, Receipts: evidence.Receipts}, nil
	case run.SettlementStatusFailed:
		evidence, err := operationToolCall.failedEvidence(outcome)
		if err != nil {
			return ToolSettlement{}, err
		}
		failure, _ := outcome.Failure()
		return ToolSettlement{Outcome: ToolOutcomeDispatchFailed, Failure: failure.Message(), Receipts: evidence.Receipts}, nil
	case run.SettlementStatusSucceeded:
		envelope, err := operationToolCall.decodeResult(outcome.Payload())
		if err != nil {
			return ToolSettlement{}, err
		}
		if envelope.ToolResult.InputRequest != nil {
			return ToolSettlement{Outcome: ToolOutcomeInputRequired, Receipts: envelope.Receipts}, nil
		}
		completion := envelope.ToolResult.Completion
		return ToolSettlement{Outcome: ToolOutcome(completion.Disposition), Result: new(completion.toolResult(call)), Receipts: envelope.Receipts}, nil
	}
	return ToolSettlement{}, ErrInvalidProtocol
}
