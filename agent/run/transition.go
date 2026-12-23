package run

import (
	"encoding/json/jsontext"
	"fmt"
	"slices"
	"time"

	"github.com/Tangerg/scope/agent/internal/enum"
	"github.com/Tangerg/scope/jsonschema/jsoncodec"
)

var ErrInvalidTransition = NewClassifiedError(FailureKindContract, "execution.transition.invalid", "run: invalid transition")

type TransitionKind string

const (
	TransitionKindInvalid   TransitionKind = ""
	TransitionKindContinue  TransitionKind = "continue"
	TransitionKindYield     TransitionKind = "yield"
	TransitionKindComplete  TransitionKind = "complete"
	TransitionKindFail      TransitionKind = "fail"
	TransitionKindTerminate TransitionKind = "terminate"
)

func (t TransitionKind) Valid() bool {
	switch t {
	case TransitionKindContinue, TransitionKindYield, TransitionKindComplete, TransitionKindFail, TransitionKindTerminate:
		return true
	default:
		return false
	}
}

func (t TransitionKind) String() string { return enum.String(t) }

type Transition struct {
	kind            TransitionKind
	consumedSignals []SignalID
	effects         []Effect
	waits           []Wait
	wakeAt          time.Time
	output          Payload
	failure         Failure
}

// Continue asks for the next Step at once.
func Continue(effects ...Effect) (Transition, error) {
	return Transition{kind: TransitionKindContinue, effects: slices.Clone(effects)}.admit()
}

// Yield asks for the next Step once a message arrives. The effects start in
// order, and waits are the questions the process offers until then.
func Yield(effects []Effect, waits ...Wait) (Transition, error) {
	return yield(time.Time{}, effects, waits)
}

// YieldUntil is a Yield that also ends at wakeAt, even if that passes before a
// recovery. The instant does not carry over to the next Yield.
func YieldUntil(wakeAt time.Time, effects []Effect, waits ...Wait) (Transition, error) {
	if wakeAt.IsZero() {
		return Transition{}, fmt.Errorf("%w: an instant to wake at is required", ErrInvalidTransition)
	}
	return yield(recordedTime(wakeAt), effects, waits)
}

func yield(wakeAt time.Time, effects []Effect, waits []Wait) (Transition, error) {
	t := Transition{kind: TransitionKindYield, effects: slices.Clone(effects), waits: slices.Clone(waits), wakeAt: wakeAt}
	slices.SortFunc(t.waits, Wait.compare)
	return t.admit()
}

func Complete(output Payload) (Transition, error) {
	return Transition{kind: TransitionKindComplete, output: output}.admit()
}

func Fail(failure Failure) (Transition, error) {
	return Transition{kind: TransitionKindFail, failure: failure}.admit()
}

// Terminate ends the process with the RequestedTermination of its [Turn]. It is
// invalid if the Turn has none.
func Terminate() Transition { return Transition{kind: TransitionKindTerminate} }

// ConsumeSignals returns t with these Signals taken out of the [Inbox]. They
// are named in the order of the Inbox.
func (t Transition) ConsumeSignals(ids ...SignalID) (Transition, error) {
	t.consumedSignals = slices.Concat(t.consumedSignals, ids)
	return t.admit()
}

func (t Transition) Kind() TransitionKind        { return t.kind }
func (t Transition) ConsumedSignals() []SignalID { return slices.Clone(t.consumedSignals) }
func (t Transition) EffectCount() int            { return len(t.effects) }
func (t Transition) Effects() []Effect           { return slices.Clone(t.effects) }
func (t Transition) Waits() []Wait               { return slices.Clone(t.waits) }
func (t Transition) WakeAt() time.Time           { return t.wakeAt }
func (t Transition) Output() (Payload, bool)     { return t.output, t.output.Valid() }
func (t Transition) Failure() (Failure, bool)    { return t.failure, t.failure.Valid() }

func (t Transition) Valid() bool { return t.kind != TransitionKindInvalid }

func (t Transition) termination() (Termination, bool) {
	switch t.kind {
	case TransitionKindComplete:
		return Termination{output: t.output}, true
	case TransitionKindFail:
		return t.failure.termination(), true
	default:
		return Termination{}, false
	}
}

func (t Transition) cancelsChild() bool {
	return slices.ContainsFunc(t.effects, Effect.cancelsChild)
}

func (t Transition) admit() (Transition, error) {
	if index := slices.IndexFunc(t.consumedSignals, func(id SignalID) bool { return !id.Valid() }); index >= 0 {
		return Transition{}, fmt.Errorf("%w: consumed signal %d has no ID", ErrInvalidTransition, index)
	}
	for index, effect := range t.effects {
		if !effect.Valid() {
			return Transition{}, fmt.Errorf("%w: effect %d is invalid", ErrInvalidTransition, index)
		}
	}
	for index, wait := range t.waits {
		if !wait.Valid() {
			return Transition{}, fmt.Errorf("%w: wait %q is invalid", ErrInvalidTransition, wait.Key)
		}
		if index > 0 && t.waits[index-1].compare(wait) >= 0 {
			return Transition{}, fmt.Errorf("%w: wait %q is repeated or out of order", ErrInvalidTransition, wait.Key)
		}
	}
	if !t.validShape() {
		return Transition{}, fmt.Errorf("%w: kind %q cannot carry these members", ErrInvalidTransition, t.kind)
	}
	return t, nil
}

func (t Transition) validShape() bool {
	switch t.kind {
	case TransitionKindContinue:
		return len(t.waits) == 0 && t.wakeAt.IsZero() && !t.output.Valid() && !t.failure.Valid()
	case TransitionKindYield:
		return !t.output.Valid() && !t.failure.Valid()
	case TransitionKindComplete:
		return t.output.Valid() && !t.failure.Valid() && t.declaresNothing()
	case TransitionKindFail:
		return t.failure.Valid() && !t.output.Valid() && t.declaresNothing()
	case TransitionKindTerminate:
		return !t.output.Valid() && !t.failure.Valid() && t.declaresNothing()
	default:
		return false
	}
}

func (t Transition) declaresNothing() bool {
	return len(t.effects) == 0 && len(t.waits) == 0 && t.wakeAt.IsZero()
}

func (t *Transition) MarshalJSONTo(encoder *jsontext.Encoder) error {
	if !t.Valid() {
		return ErrInvalidTransition
	}
	return jsoncodec.Encode(encoder, &transitionWire{
		Kind: t.kind, ConsumedSignals: t.consumedSignals, Effects: t.effects, Waits: t.waits, WakeAt: t.wakeAt, Output: t.output, Failure: t.failure,
	})
}

func (t *Transition) UnmarshalJSONFrom(decoder *jsontext.Decoder) error {
	wire, err := jsoncodec.Decode[transitionWire](decoder)
	if err != nil {
		return err
	}
	value, err := Transition{kind: wire.Kind, consumedSignals: wire.ConsumedSignals, effects: wire.Effects, waits: wire.Waits, wakeAt: wire.WakeAt, output: wire.Output, failure: wire.Failure}.admit()
	if err != nil {
		return err
	}
	*t = value
	return nil
}

func (t Transition) equal(other Transition) bool {
	return t.Valid() && other.Valid() && t.kind == other.kind && slices.Equal(t.consumedSignals, other.consumedSignals) &&
		slices.EqualFunc(t.effects, other.effects, Effect.Equal) &&
		slices.EqualFunc(t.waits, other.waits, Wait.equal) && t.wakeAt.Equal(other.wakeAt) &&
		t.output.Equal(other.output) && t.failure == other.failure
}

type transitionWire struct {
	Kind            TransitionKind `json:"kind"`
	ConsumedSignals []SignalID     `json:"consumed_signals,omitempty"`
	Effects         []Effect       `json:"effects,omitempty"`
	Waits           []Wait         `json:"waits,omitempty"`
	WakeAt          time.Time      `json:"wake_at,omitzero"`
	Output          Payload        `json:"output,omitzero"`
	Failure         Failure        `json:"failure,omitzero"`
}
