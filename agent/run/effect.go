package run

import (
	"encoding/json/jsontext"
	"fmt"

	"github.com/Tangerg/scope/agent/internal/enum"
	"github.com/Tangerg/scope/agent/internal/jsonwire"
	"github.com/Tangerg/scope/jsonschema/jsoncodec"
)

var ErrInvalidEffect = NewClassifiedError(FailureKindContract, "execution.effect.invalid", "run: invalid effect")

type EffectTarget string

const (
	EffectTargetInvalid    EffectTarget = ""
	EffectTargetFramework  EffectTarget = "framework"
	EffectTargetDispatcher EffectTarget = "dispatcher"
)

func (e EffectTarget) Valid() bool { return e == EffectTargetFramework || e == EffectTargetDispatcher }

func (e EffectTarget) String() string { return enum.String(e) }

// Effect holds one immutable operation. Only its wire form has optional fields.
type Effect struct {
	operation effectOperation
}

type effectOperation interface {
	effectWire() effectWire
	equalOperation(effectOperation) bool
}

// dispatcherCall is an external operation together with the replay policy its
// creator guarantees. The policy travels with the operation so that the Step
// declaring it is its only owner: replay compares it, and nothing at dispatch
// time can supply or change it.
type dispatcherCall struct {
	Payload Payload      `json:"payload"`
	Policy  EffectPolicy `json:"policy"`
}

func (d *dispatcherCall) effectWire() effectWire { return effectWire{Call: d} }

func (d *dispatcherCall) equalOperation(other effectOperation) bool {
	call, ok := other.(*dispatcherCall)
	return ok && d.Payload.Equal(call.Payload) && d.Policy.Equal(call.Policy)
}

// NewDispatcherEffect declares an external operation for the Program's
// Dispatcher together with the replay policy and capabilities it requires.
func NewDispatcherEffect(payload Payload, policy EffectPolicy) (Effect, error) {
	return (&dispatcherCall{Payload: payload, Policy: policy}).effect()
}

func (d *dispatcherCall) effect() (Effect, error) {
	if !d.Payload.Valid() {
		return Effect{}, fmt.Errorf("%w: a dispatcher Effect requires a payload", ErrInvalidPayload)
	}
	if !d.Policy.Valid() {
		return Effect{}, fmt.Errorf("%w: a dispatcher Effect requires a valid policy", ErrInvalidEffect)
	}
	return Effect{operation: d}, nil
}

func (e Effect) Target() EffectTarget {
	switch e.operation.(type) {
	case nil:
		return EffectTargetInvalid
	case *dispatcherCall:
		return EffectTargetDispatcher
	default:
		return EffectTargetFramework
	}
}

// Policy returns the policy a dispatcher Effect declared. Framework Effects
// are the kernel's own and always repeat under their identity.
func (e Effect) Policy() EffectPolicy {
	if call, ok := e.operation.(*dispatcherCall); ok {
		return call.Policy
	}
	if e.Valid() {
		return EffectPolicy{Replay: ReplayPolicySameIdentity}
	}
	return EffectPolicy{}
}

func (e Effect) permitsReplay() bool { return e.Policy().Replay == ReplayPolicySameIdentity }

func (e Effect) Payload() Payload {
	if call, ok := e.operation.(*dispatcherCall); ok {
		return call.Payload
	}
	return Payload{}
}

func (e Effect) startsChild() bool {
	_, ok := e.operation.(*ChildSpec)
	return ok
}

func (e Effect) cancelsChild() bool {
	_, ok := e.operation.(*childCancellation)
	return ok
}

// ChildStart reports the child a framework Effect starts.
func (e Effect) ChildStart() (ChildSpec, bool) {
	if start, ok := e.operation.(*ChildSpec); ok {
		return *start, true
	}
	return ChildSpec{}, false
}

func (e Effect) Valid() bool { return e.operation != nil }

func (e *Effect) MarshalJSONTo(encoder *jsontext.Encoder) error {
	if !e.Valid() {
		return ErrInvalidEffect
	}
	wire := e.operation.effectWire()
	return jsoncodec.Encode(encoder, &wire)
}

func (e *Effect) UnmarshalJSONFrom(decoder *jsontext.Decoder) error {
	wire, err := jsoncodec.Decode[effectWire](decoder)
	if err != nil {
		return err
	}
	if !jsonwire.ExactlyOne(wire.Call != nil, wire.ChildStart != nil, wire.ChildSignal != nil, wire.ChildCancel != nil) {
		return ErrInvalidEffect
	}
	var value Effect
	switch {
	case wire.Call != nil:
		value, err = wire.Call.effect()
	case wire.ChildStart != nil:
		value = Effect{operation: wire.ChildStart}
	case wire.ChildSignal != nil:
		value, err = wire.ChildSignal.effect()
	default:
		value, err = wire.ChildCancel.effect()
	}
	if err != nil {
		return fmt.Errorf("%w: %w", ErrInvalidEffect, err)
	}
	*e = value
	return nil
}

// Equal compares the declared operations without re-encoding payloads.
// A zero Effect cannot supply evidence of a committed operation.
func (e Effect) Equal(other Effect) bool {
	return e.Valid() && e.operation.equalOperation(other.operation)
}

type effectWire struct {
	Call        *dispatcherCall    `json:"call,omitzero"`
	ChildStart  *ChildSpec         `json:"child_start,omitzero"`
	ChildSignal *childSignal       `json:"child_signal,omitzero"`
	ChildCancel *childCancellation `json:"child_cancel,omitzero"`
}
