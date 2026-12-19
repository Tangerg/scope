package interaction

import (
	"fmt"
	"slices"

	"github.com/Tangerg/scope/agent/run"
	"github.com/Tangerg/scope/core/chat"
	"github.com/Tangerg/scope/core/invocation"
	"github.com/Tangerg/scope/core/metering"
)

// ModelOutcome belongs to the complete model invocation, including middleware.
// Failed does not establish token use.
type ModelOutcome string

const (
	ModelOutcomeInvalid     ModelOutcome = ""
	ModelOutcomeSucceeded   ModelOutcome = "succeeded"
	ModelOutcomeFailed      ModelOutcome = "failed"
	ModelOutcomeNotExecuted ModelOutcome = "not_executed"
	ModelOutcomeUnknown     ModelOutcome = "unknown"
)

func (m ModelOutcome) Valid() bool {
	switch m {
	case ModelOutcomeSucceeded, ModelOutcomeFailed, ModelOutcomeNotExecuted, ModelOutcomeUnknown:
		return true
	default:
		return false
	}
}

func failedModelOutcome(failure run.Failure) ModelOutcome {
	if failure.Classification() == FailureModelNotExecuted {
		return ModelOutcomeNotExecuted
	}
	return ModelOutcomeFailed
}

// ModelSettlement is a detached projection of the committed Effect settlement.
// Response retains generation even when postprocessing failed or is uncertain;
// its presence cannot prove middleware success. Only NotExecuted establishes
// that no provider work ran. Receipts are the auxiliary calls of this attempt.
type ModelSettlement struct {
	Outcome  ModelOutcome       `json:"outcome"`
	Response *chat.Response     `json:"response,omitzero"`
	Failure  string             `json:"failure,omitzero"`
	Receipts []metering.Receipt `json:"usage_receipts,omitzero"`
}

func (m ModelSettlement) Clone() ModelSettlement {
	m.Response = m.Response.Clone()
	m.Receipts = slices.Clone(m.Receipts)
	return m
}

func (m ModelSettlement) evidence() failureEvidence {
	return failureEvidence{Response: m.Response, Receipts: m.Receipts}
}

// ValidateResolution checks a proposed classification against the work
// already observed for this call. Only an unknown can be resolved.
func (m ModelSettlement) ValidateResolution(next ModelOutcome) error {
	if m.Outcome != ModelOutcomeUnknown || !next.Valid() || next == ModelOutcomeUnknown {
		return ErrInvalidProtocol
	}
	if next == ModelOutcomeNotExecuted && m.evidence().confirmsExecution() {
		return ErrInvalidProtocol
	}
	return nil
}

// Only a non-execution claim needs to decode the previous attempt.
func checkModelResolution(unknown run.Settlement, failure run.Failure) error {
	next := failedModelOutcome(failure)
	if !unknown.Valid() || next != ModelOutcomeNotExecuted {
		return nil
	}
	previous, err := DecodeModelSettlement(unknown)
	if err != nil {
		return err
	}
	return previous.ValidateResolution(next)
}

func (m ModelSettlement) Validate() error {
	if err := validateReceiptOrder(m.Receipts); err != nil {
		return fmt.Errorf("%w: %w", ErrInvalidModelSettlement, err)
	}
	for _, receipt := range m.Receipts {
		if err := receipt.Validate(); err != nil {
			return fmt.Errorf("%w: %w", ErrInvalidModelSettlement, err)
		}
	}
	if m.Failure != "" && !run.ValidDiagnostic(m.Failure) {
		return fmt.Errorf("%w: failure must be a bounded diagnostic", ErrInvalidModelSettlement)
	}
	if m.Response != nil {
		if err := m.Response.Validate(); err != nil {
			return fmt.Errorf("%w: response: %w", ErrInvalidModelSettlement, err)
		}
	}
	switch m.Outcome {
	case ModelOutcomeSucceeded:
		if m.Response == nil || m.Failure != "" {
			return fmt.Errorf("%w: success requires only a response", ErrInvalidModelSettlement)
		}
	case ModelOutcomeNotExecuted:
		if m.evidence().confirmsExecution() || m.Failure == "" {
			return fmt.Errorf("%w: non-execution requires a diagnostic and no observed work", ErrInvalidModelSettlement)
		}
	case ModelOutcomeFailed:
		if m.Failure == "" {
			return fmt.Errorf("%w: failed invocation requires a diagnostic", ErrInvalidModelSettlement)
		}
	case ModelOutcomeUnknown:
		if m.Response != nil && m.Failure == "" {
			return fmt.Errorf("%w: known response with unknown invocation requires a diagnostic", ErrInvalidModelSettlement)
		}
	default:
		return fmt.Errorf("%w: a settlement must establish an observed outcome", ErrInvalidModelSettlement)
	}
	return nil
}

func modelFailureSettlement(response *chat.Response, cause error, receipts []metering.Receipt) (run.Settlement, error) {
	if cause == nil {
		return run.Settlement{}, ErrInvalidModelSettlement
	}
	evidence := failureEvidence{Response: response, Receipts: receipts}
	kind := invocation.ClassifyFailure(cause)
	if kind == invocation.FailureNotExecuted && evidence.confirmsExecution() {
		kind = invocation.FailureUnknown
		cause = fmt.Errorf("interaction: observed model work contradicts non-execution: %w", cause)
	}
	diagnostic := run.NormalizeDiagnostic(cause.Error())
	switch kind {
	case invocation.FailureUnknown:
		return (dispatchUncertainty{Model: &modelUncertainty{Diagnostic: diagnostic, Response: response}, Receipts: receipts}).settlement()
	case invocation.FailureNotExecuted:
		return evidence.settlement(FailureModelNotExecuted, diagnostic)
	default:
		return evidence.settlement(FailureModelFailed, diagnostic)
	}
}
