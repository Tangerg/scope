package interaction

import (
	"fmt"
	"slices"

	"github.com/Tangerg/scope/agent/internal/enum"
	"github.com/Tangerg/scope/agent/run"
	"github.com/Tangerg/scope/core/chat"
	"github.com/Tangerg/scope/core/metering"
)

// ModelOutcome is the outcome of a model call, including its middleware. A
// failed call may still have used tokens.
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

// DecodeModelSettlement decodes the outcome of a model call Effect, including
// one recorded for an interrupted call.
func DecodeModelSettlement(outcome run.Settlement) (ModelSettlement, error) {
	model, err := operationModelCall.read(outcome)
	if err != nil {
		return ModelSettlement{}, err
	}
	return model.modelSettlement(), nil
}

// ModelSettlement is the outcome of a model call. A failed or unknown call may
// have a Response, because middleware can fail after the model has answered.
// Only ModelOutcomeNotExecuted means that the model did not run. Receipts are
// the auxiliary usage of this attempt.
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
