package run

import (
	"encoding/json/jsontext"
	"fmt"
	"slices"

	"github.com/Tangerg/scope/agent/internal/enum"
	"github.com/Tangerg/scope/jsonschema/jsoncodec"
)

var ErrInvalidSettlement = NewClassifiedError(FailureKindContract, "runtime.settlement.invalid", "run: invalid effect settlement")

// SettlementStatus is the outcome of an Effect. Unknown means that the work may
// or may not have happened.
type SettlementStatus string

const (
	SettlementStatusInvalid   SettlementStatus = ""
	SettlementStatusSucceeded SettlementStatus = "succeeded"
	SettlementStatusFailed    SettlementStatus = "failed"
	SettlementStatusUnknown   SettlementStatus = "unknown"
)

func (SettlementStatus) JSONSchemaEnum() []string {
	return []string{string(SettlementStatusSucceeded), string(SettlementStatusFailed), string(SettlementStatusUnknown)}
}

func (s SettlementStatus) Valid() bool { return slices.Contains(s.JSONSchemaEnum(), string(s)) }

func (s SettlementStatus) String() string { return enum.String(s) }

// Settlement is the outcome of an Effect. A success has a Payload; a failure
// has a Failure and maybe a Payload; an Unknown outcome has a Payload from the
// Dispatcher or an Interruption. Only a definite outcome reaches the process,
// as a [Completion].
type Settlement struct {
	status  SettlementStatus
	payload Payload
	failure Failure
}

func NewSettlement(status SettlementStatus, payload Payload) (Settlement, error) {
	if status == SettlementStatusFailed {
		return Settlement{}, fmt.Errorf("%w: failed settlements require a Failure", ErrInvalidSettlement)
	}
	if !status.Valid() {
		return Settlement{}, fmt.Errorf("%w: a status is required", ErrInvalidSettlement)
	}
	if !payload.Valid() {
		return Settlement{}, fmt.Errorf("%w: a %s settlement requires a payload", ErrInvalidSettlement, status)
	}
	return Settlement{status: status, payload: payload}, nil
}

func NewFailedSettlement(failure Failure, details Payload) (Settlement, error) {
	if !failure.Valid() {
		return Settlement{}, ErrInvalidFailure
	}
	return Settlement{status: SettlementStatusFailed, payload: details, failure: failure}, nil
}

func (s Settlement) Status() SettlementStatus { return s.status }

func (s Settlement) Payload() Payload { return s.payload }

func (s Settlement) Failure() (Failure, bool) {
	if s.status != SettlementStatusFailed {
		return Failure{}, false
	}
	return s.failure, true
}

// Interruption returns why an Unknown outcome has no Payload.
func (s Settlement) Interruption() (Failure, bool) {
	if s.status != SettlementStatusUnknown {
		return Failure{}, false
	}
	return s.failure, s.failure.Valid()
}

func (s Settlement) Valid() bool { return s.status != SettlementStatusInvalid }

func interruptedSettlement(failure Failure) Settlement {
	return Settlement{status: SettlementStatusUnknown, failure: failure}
}

func (s *Settlement) MarshalJSONTo(encoder *jsontext.Encoder) error {
	if !s.Valid() {
		return ErrInvalidSettlement
	}
	return jsoncodec.Encode(encoder, &settlementWire{Status: s.status, Payload: s.payload, Failure: s.failure})
}

func (s *Settlement) UnmarshalJSONFrom(decoder *jsontext.Decoder) error {
	wire, err := jsoncodec.Decode[settlementWire](decoder)
	if err != nil {
		return fmt.Errorf("%w: decode: %w", ErrInvalidSettlement, err)
	}
	var value Settlement
	switch {
	case !wire.Failure.Valid():
		value, err = NewSettlement(wire.Status, wire.Payload)
	case wire.Status == SettlementStatusFailed, wire.Status == SettlementStatusUnknown && !wire.Payload.Valid():
		value = Settlement{status: wire.Status, payload: wire.Payload, failure: wire.Failure}
	default:
		return ErrInvalidSettlement
	}
	if err != nil {
		return err
	}
	*s = value
	return nil
}

func (Settlement) JSONSchemaModel() any { return settlementWire{} }

type settlementWire struct {
	Status  SettlementStatus `json:"status"`
	Payload Payload          `json:"payload,omitzero"`
	Failure Failure          `json:"failure,omitzero"`
}

func appliedSettlement() Settlement {
	return Settlement{status: SettlementStatusSucceeded, payload: Payload{data: []byte(`{}`)}}
}
