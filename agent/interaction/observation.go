package interaction

import (
	"fmt"

	"github.com/Tangerg/scope/agent/run"
	"github.com/Tangerg/scope/core/chat"
	"github.com/Tangerg/scope/core/metering"
	"github.com/Tangerg/scope/core/tool"
)

type modelUncertainty struct {
	Diagnostic string         `json:"diagnostic"`
	Response   *chat.Response `json:"response,omitzero"`
}

type toolUncertainty struct {
	Diagnostic string       `json:"diagnostic"`
	Evidence   *tool.Output `json:"evidence,omitzero"`
}

type dispatchUncertainty struct {
	Model       *modelUncertainty  `json:"model,omitzero"`
	Tool        *toolUncertainty   `json:"tool,omitzero"`
	Preparation string             `json:"preparation,omitzero"`
	Receipts    []metering.Receipt `json:"usage_receipts,omitzero"`
}

func (d dispatchUncertainty) diagnostic() (string, error) {
	if err := validateReceiptOrder(d.Receipts); err != nil {
		return "", err
	}
	var diagnostic string
	switch {
	case d.Model != nil && d.Tool == nil && d.Preparation == "":
		diagnostic = d.Model.Diagnostic
	case d.Model == nil && d.Tool != nil && d.Preparation == "":
		diagnostic = d.Tool.Diagnostic
	case d.Model == nil && d.Tool == nil:
		diagnostic = d.Preparation
	default:
		return "", ErrInvalidProtocol
	}
	if !run.ValidDiagnostic(diagnostic) {
		return "", ErrInvalidProtocol
	}
	return diagnostic, nil
}

func (d dispatchUncertainty) modelSettlement() (ModelSettlement, error) {
	diagnostic, err := d.diagnostic()
	if err != nil {
		return ModelSettlement{}, err
	}
	if d.Model == nil {
		return ModelSettlement{}, ErrInvalidProtocol
	}
	return ModelSettlement{Outcome: ModelOutcomeUnknown, Failure: diagnostic, Response: d.Model.Response, Receipts: d.Receipts}, nil
}

func (d dispatchUncertainty) toolSettlement() (ToolSettlement, error) {
	diagnostic, err := d.diagnostic()
	if err != nil {
		return ToolSettlement{}, err
	}
	if d.Tool == nil {
		return ToolSettlement{}, ErrInvalidProtocol
	}
	return ToolSettlement{Outcome: ToolOutcomeUnknown, Failure: diagnostic, Evidence: d.Tool.Evidence, Receipts: d.Receipts}, nil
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

// DispatchIntent describes the declared operation of an Interaction dispatcher
// Effect. DecodeDispatchIntent returns a PreparationIntent, ModelCallIntent,
// or ToolCallIntent, each detached from the committed effect.
type DispatchIntent interface{ dispatchIntent() }

// PreparationIntent identifies the model call a context preparation serves.
type PreparationIntent struct{ Sequence uint64 }

func (PreparationIntent) dispatchIntent() {}

// ModelCallIntent describes the request as sent. The committed sequence
// preserves child identity even in a filtered history. PreparedBy identifies
// the preparation within the same process, or is zero if none was applied.
// AppliedSteerSignalIDs identify the signals whose messages the call carries
// first. Annotation is the context preparer's committed note for the host.
type ModelCallIntent struct {
	Sequence              uint64             `json:"model_call_sequence"`
	Request               *chat.Request      `json:"request"`
	PreparedBy            run.EffectPosition `json:"prepared_by,omitzero"`
	AppliedSteerSignalIDs []run.SignalID     `json:"applied_steer_signal_ids,omitempty"`
	Annotation            run.Payload        `json:"annotation,omitzero"`
}

func (ModelCallIntent) dispatchIntent() {}

// The chat codec admits the entire request on both encode and decode.
// Tool choice is reserved to the program and is absent from Input.
func (m ModelCallIntent) validate() error {
	if m.Sequence == 0 || m.Request == nil || m.Request.ToolChoice != nil {
		return fmt.Errorf("%w: invalid model call request", ErrInvalidProtocol)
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
		return *envelope.ModelCall, nil
	case envelope.ToolCall != nil:
		call := envelope.ToolCall
		intent := ToolCallIntent{Call: call.Call}
		if call.Resume != nil {
			intent.ContinuationOf = call.Resume.Reference
		}
		return intent, nil
	default:
		return PreparationIntent{Sequence: envelope.Preparation.ModelCallSequence}, nil
	}
}

// DecodeModelSettlement projects a committed model outcome, including an
// interruption that supplied no dispatcher evidence.
func DecodeModelSettlement(outcome run.Settlement) (ModelSettlement, error) {
	switch outcome.Status() {
	case run.SettlementStatusUnknown:
		if cause, interrupted := outcome.Interruption(); interrupted {
			return ModelSettlement{Outcome: ModelOutcomeUnknown, Failure: cause.Message()}, nil
		}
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
// [HistoryProjection.SettledResults] admits completed outputs against a bound Program.
func DecodeToolSettlement(call chat.ToolCall, outcome run.Settlement) (ToolSettlement, error) {
	if call.Validate() != nil || !outcome.Valid() {
		return ToolSettlement{}, ErrInvalidProtocol
	}
	if failure, failed := outcome.Failure(); failed {
		details, err := operationToolCall.failedEvidence(outcome)
		if err != nil {
			return ToolSettlement{}, err
		}
		return ToolSettlement{Outcome: ToolOutcomeDispatchFailed, Failure: failure.Message(), Receipts: details.Receipts}, nil
	}
	if outcome.Status() == run.SettlementStatusUnknown {
		if cause, interrupted := outcome.Interruption(); interrupted {
			return ToolSettlement{Outcome: ToolOutcomeUnknown, Failure: cause.Message()}, nil
		}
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
		return ToolSettlement{Outcome: ToolOutcomeInputRequired, Receipts: envelope.Receipts}, nil
	}
	completion := envelope.ToolResult.Completion
	return ToolSettlement{Outcome: ToolOutcome(completion.Disposition), Result: new(completion.toolResult(call)), Receipts: envelope.Receipts}, nil
}
