package interaction

import (
	"fmt"
	"slices"

	"github.com/Tangerg/scope/agent/internal/enum"
	"github.com/Tangerg/scope/agent/run"
	"github.com/Tangerg/scope/core/chat"
	"github.com/Tangerg/scope/core/metering"
)

// ModelOutcome belongs to the complete model invocation, including middleware.
// ModelOutcomeFailed says nothing about token use.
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

func (m ModelOutcome) String() string { return enum.String(m) }

// DecodeModelSettlement projects a committed model outcome, including an
// interruption that supplied no dispatcher evidence.
func DecodeModelSettlement(outcome run.Settlement) (ModelSettlement, error) {
	model, err := operationModelCall.read(outcome)
	if err != nil {
		return ModelSettlement{}, err
	}
	return ModelSettlement{Outcome: model.modelOutcome(), Response: model.Response, Diagnostic: model.diagnostic, Receipts: model.Receipts}, nil
}

// ModelSettlement is a detached projection of the committed Effect settlement.
// Response retains generation even when postprocessing failed or is uncertain;
// its presence cannot prove middleware success. Only ModelOutcomeNotExecuted
// establishes that no provider work ran. Receipts are the auxiliary calls of
// this attempt.
type ModelSettlement struct {
	Outcome    ModelOutcome       `json:"outcome"`
	Response   *chat.Response     `json:"response,omitzero"`
	Diagnostic string             `json:"diagnostic,omitzero"`
	Receipts   []metering.Receipt `json:"usage_receipts,omitzero"`
}

func (m ModelSettlement) Clone() ModelSettlement {
	m.Response = m.Response.Clone()
	m.Receipts = slices.Clone(m.Receipts)
	return m
}

func (m ModelSettlement) observed() observedWork {
	return observedWork{Response: m.Response, Receipts: m.Receipts}
}

// ValidateResolution checks a proposed classification against the work
// already observed for this call. Only an unknown can be resolved.
func (m ModelSettlement) ValidateResolution(next ModelOutcome) error {
	if m.Outcome != ModelOutcomeUnknown {
		return fmt.Errorf("%w: a %s model call is already resolved", ErrInvalidProtocol, m.Outcome)
	}
	if !next.Valid() || next == ModelOutcomeUnknown {
		return fmt.Errorf("%w: a resolution must be a definite outcome", ErrInvalidProtocol)
	}
	if next == ModelOutcomeNotExecuted && m.observed().confirmsExecution() {
		return fmt.Errorf("%w: observed work proves the model call ran", ErrInvalidProtocol)
	}
	return nil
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
	if m.Diagnostic != "" && !run.ValidDiagnostic(m.Diagnostic) {
		return fmt.Errorf("%w: diagnostic must be bounded text", ErrInvalidModelSettlement)
	}
	if m.Response != nil {
		if err := m.Response.Validate(); err != nil {
			return fmt.Errorf("%w: response: %w", ErrInvalidModelSettlement, err)
		}
	}
	switch m.Outcome {
	case ModelOutcomeSucceeded:
		if m.Response == nil || m.Diagnostic != "" {
			return fmt.Errorf("%w: success requires only a response", ErrInvalidModelSettlement)
		}
	case ModelOutcomeNotExecuted:
		if m.observed().confirmsExecution() || m.Diagnostic == "" {
			return fmt.Errorf("%w: non-execution requires a diagnostic and no observed work", ErrInvalidModelSettlement)
		}
	case ModelOutcomeFailed:
		if m.Diagnostic == "" {
			return fmt.Errorf("%w: failed invocation requires a diagnostic", ErrInvalidModelSettlement)
		}
	case ModelOutcomeUnknown:
		if m.Response != nil && m.Diagnostic == "" {
			return fmt.Errorf("%w: known response with unknown invocation requires a diagnostic", ErrInvalidModelSettlement)
		}
	default:
		return fmt.Errorf("%w: a settlement must establish an observed outcome", ErrInvalidModelSettlement)
	}
	return nil
}
