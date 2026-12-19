package run

import (
	"encoding/json/jsontext"
	"errors"
	"fmt"

	"github.com/Tangerg/scope/agent/internal/enum"
	"github.com/Tangerg/scope/agent/internal/jsonwire"
	"github.com/Tangerg/scope/jsonschema/jsoncodec"
)

var ErrInvalidSettlement = errors.New("run: invalid effect settlement")

// SettlementStatus records whether an Effect definitely succeeded, definitely
// failed, or has an unknown external result. Unknown never implies safe retry.
type SettlementStatus string

const (
	SettlementStatusInvalid   SettlementStatus = ""
	SettlementStatusSucceeded SettlementStatus = "succeeded"
	SettlementStatusFailed    SettlementStatus = "failed"
	SettlementStatusUnknown   SettlementStatus = "unknown"
)

func (s SettlementStatus) Valid() bool {
	switch s {
	case SettlementStatusSucceeded, SettlementStatusFailed, SettlementStatusUnknown:
		return true
	default:
		return false
	}
}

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
	status     SettlementStatus
	payload    Payload
	diagnostic *Failure
}

func NewSettlement(status SettlementStatus, payload Payload) (Settlement, error) {
	if status == SettlementStatusFailed {
		return Settlement{}, fmt.Errorf("%w: failed settlements require a Failure", ErrInvalidSettlement)
	}
	if !status.Valid() || !payload.Valid() {
		return Settlement{}, ErrInvalidSettlement
	}
	return Settlement{status: status, payload: payload}, nil
}

func NewFailedSettlement(failure Failure, details Payload) (Settlement, error) {
	if !failure.Valid() {
		return Settlement{}, ErrInvalidFailure
	}
	return Settlement{status: SettlementStatusFailed, payload: details, diagnostic: &failure}, nil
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
	return *s.diagnostic, true
}

// Interruption explains why the result could not be established. It
// neither proves that the Effect failed nor authorizes another attempt.
func (s Settlement) Interruption() (Failure, bool) {
	if s.status != SettlementStatusUnknown || s.diagnostic == nil {
		return Failure{}, false
	}
	return *s.diagnostic, true
}

// Valid distinguishes the zero value from an admitted settlement.
func (s Settlement) Valid() bool { return s.status != SettlementStatusInvalid }

func interruptedSettlement(failure Failure) Settlement {
	return Settlement{status: SettlementStatusUnknown, diagnostic: &failure}
}

func (s *Settlement) MarshalJSONTo(encoder *jsontext.Encoder) error {
	if !s.Valid() {
		return ErrInvalidSettlement
	}
	return jsoncodec.Encode(encoder, &settlementWire{Status: s.status, Payload: s.payload, Failure: s.diagnostic})
}

func (s *Settlement) UnmarshalJSON(data []byte) error {
	wire, err := jsonwire.Decode[settlementWire](data)
	if err != nil {
		return fmt.Errorf("%w: decode: %w", ErrInvalidSettlement, err)
	}
	var value Settlement
	switch {
	case wire.Failure == nil:
		value, err = NewSettlement(wire.Status, wire.Payload)
	case wire.Status == SettlementStatusFailed, wire.Status == SettlementStatusUnknown && !wire.Payload.Valid():
		// Failure.UnmarshalJSON admitted this diagnostic into fresh storage.
		value = Settlement{status: wire.Status, payload: wire.Payload, diagnostic: wire.Failure}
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
	Failure *Failure         `json:"failure,omitzero"`
}

// Framework Effects settle with payloads the kernel defines: a child start
// names the started child, a child signal or cancellation carries an empty
// object, and a rejection carries its Failure. These constructors and
// ChildStartResult are their one codec, so strategies never depend on the
// encoding.
func frameworkSettlement(value any) (Settlement, error) {
	payload, err := EncodePayload(value)
	if err != nil {
		return Settlement{}, err
	}
	return Settlement{status: SettlementStatusSucceeded, payload: payload}, nil
}

func childStartedSettlement(child ProcessID) (Settlement, error) { return frameworkSettlement(child) }

func appliedSettlement() (Settlement, error) { return frameworkSettlement(struct{}{}) }

// ChildStartResult reads the outcome of a child start: the started child, or
// the Failure that rejected the start. Exactly one of them is valid.
func (s Settlement) ChildStartResult() (ProcessID, Failure, error) {
	switch s.status {
	case SettlementStatusSucceeded:
		child, err := s.payload.Decode[ProcessID]()
		if err != nil || !child.Valid() {
			return ProcessID{}, Failure{}, fmt.Errorf("%w: child start did not name its child", ErrInvalidSettlement)
		}
		return child, Failure{}, nil
	case SettlementStatusFailed:
		return ProcessID{}, *s.diagnostic, nil
	default:
		return ProcessID{}, Failure{}, fmt.Errorf("%w: child start outcome is not definite", ErrInvalidSettlement)
	}
}
