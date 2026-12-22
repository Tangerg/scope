package run

import (
	"encoding/json/jsontext"
	"fmt"
	"slices"

	"github.com/Tangerg/scope/agent/internal/enum"
	"github.com/Tangerg/scope/jsonschema/jsoncodec"
)

var ErrInvalidSettlement = NewClassifiedError(FailureKindContract, "runtime.settlement.invalid", "run: invalid effect settlement")

// SettlementStatus records whether an Effect definitely succeeded, definitely
// failed, or has an unknown external result. Unknown never implies safe retry.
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

// Settlement is the immutable final fact for one Effect. The Effect it answers
// owns the EffectID, so a Settlement is addressed by where it is returned or
// recorded rather than by a copy of that identity. Status owns whether the
// Effect definitely succeeded, definitely failed, or remains unknown.
// A definite failure may include domain evidence. An unknown result has
// either dispatcher evidence (including explicit JSON null) or an interruption
// explaining why no evidence was obtained. Only definite results become
// Completion messages.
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

// Payload returns domain evidence. It is absent for an interruption and
// may be absent for a definite failure.
func (s Settlement) Payload() Payload { return s.payload }

// Failure reports only a definite failure of the Effect.
func (s Settlement) Failure() (Failure, bool) {
	if s.status != SettlementStatusFailed {
		return Failure{}, false
	}
	return s.failure, true
}

// Interruption explains why the result could not be established. It
// neither proves that the Effect failed nor authorizes another attempt.
func (s Settlement) Interruption() (Failure, bool) {
	if s.status != SettlementStatusUnknown {
		return Failure{}, false
	}
	return s.failure, s.failure.Valid()
}

// Valid distinguishes the zero value from an admitted settlement.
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

// Both child controls acknowledge success with the canonical empty object.
func appliedSettlement() Settlement {
	return Settlement{status: SettlementStatusSucceeded, payload: Payload{data: []byte(`{}`)}}
}
