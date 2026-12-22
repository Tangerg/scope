package run

import (
	"encoding/json/jsontext"
	"errors"
	"slices"

	"github.com/Tangerg/scope/agent/internal/enum"
	"github.com/Tangerg/scope/jsonschema/jsoncodec"
)

var ErrInvalidTransition = errors.New("run: invalid transition")

type TransitionKind string

const (
	TransitionKindInvalid  TransitionKind = ""
	TransitionKindContinue TransitionKind = "continue"
	TransitionKindYield    TransitionKind = "yield"
	TransitionKindComplete TransitionKind = "complete"
	TransitionKindFail     TransitionKind = "fail"
)

func (t TransitionKind) Valid() bool {
	switch t {
	case TransitionKindContinue, TransitionKindYield, TransitionKindComplete, TransitionKindFail:
		return true
	default:
		return false
	}
}

func (t TransitionKind) String() string { return enum.String(t) }

type Transition struct {
	kind     TransitionKind
	consumed uint32
	effects  []Effect
	waits    []Wait
	output   Payload
	failure  Failure
}

func Continue(consumed uint32, effects ...Effect) (Transition, error) {
	return Transition{kind: TransitionKindContinue, consumed: consumed, effects: slices.Clone(effects)}.admit()
}

// Yield declares effects in dispatch order and waits as a set keyed by
// WaitKey. Waits are exposed and persisted in key order.
func Yield(consumed uint32, effects []Effect, waits ...Wait) (Transition, error) {
	t := Transition{kind: TransitionKindYield, consumed: consumed, effects: slices.Clone(effects), waits: slices.Clone(waits)}
	slices.SortFunc(t.waits, Wait.compare)
	return t.admit()
}

func Complete(consumed uint32, output Payload) (Transition, error) {
	return Transition{kind: TransitionKindComplete, consumed: consumed, output: output}.admit()
}

func Fail(consumed uint32, failure Failure) (Transition, error) {
	return Transition{kind: TransitionKindFail, consumed: consumed, failure: failure}.admit()
}

func (t Transition) Kind() TransitionKind     { return t.kind }
func (t Transition) Consumed() uint32         { return t.consumed }
func (t Transition) EffectCount() int         { return len(t.effects) }
func (t Transition) Effects() []Effect        { return slices.Clone(t.effects) }
func (t Transition) Waits() []Wait            { return slices.Clone(t.waits) }
func (t Transition) Output() (Payload, bool)  { return t.output, t.output.Valid() }
func (t Transition) Failure() (Failure, bool) { return t.failure, t.failure.Valid() }

// Valid distinguishes the zero value from an admitted Transition.
func (t Transition) Valid() bool { return t.kind != TransitionKindInvalid }

// termination reports how the process ends when t is its last Step.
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

// conform checks a completing output against the Program that produced it.
func (t Transition) conform(program Descriptor) (Transition, error) {
	if !t.output.Valid() {
		return t, nil
	}
	output, err := program.AdmitOutput(t.output)
	if err != nil {
		return Transition{}, err
	}
	t.output = output
	return t, nil
}

func (t Transition) cancelsChild() bool {
	return slices.ContainsFunc(t.effects, Effect.cancelsChild)
}

// admit is the one rule every constructed or decoded Transition passes.
func (t Transition) admit() (Transition, error) {
	if !t.declarationsValid() || !t.shapeMatchesKind() {
		return Transition{}, ErrInvalidTransition
	}
	return t, nil
}

func (t Transition) declarationsValid() bool {
	for _, effect := range t.effects {
		if !effect.Valid() {
			return false
		}
	}
	for index, wait := range t.waits {
		if !wait.Valid() || index > 0 && t.waits[index-1].compare(wait) >= 0 {
			return false
		}
	}
	return true
}

// shapeMatchesKind requires each kind to carry exactly the members it owns.
func (t Transition) shapeMatchesKind() bool {
	switch t.kind {
	case TransitionKindContinue:
		return len(t.waits) == 0 && !t.output.Valid() && !t.failure.Valid()
	case TransitionKindYield:
		return !t.output.Valid() && !t.failure.Valid()
	case TransitionKindComplete:
		return t.output.Valid() && !t.failure.Valid() && len(t.effects) == 0 && len(t.waits) == 0
	case TransitionKindFail:
		return t.failure.Valid() && !t.output.Valid() && len(t.effects) == 0 && len(t.waits) == 0
	default:
		return false
	}
}

func (t *Transition) MarshalJSONTo(encoder *jsontext.Encoder) error {
	if !t.Valid() {
		return ErrInvalidTransition
	}
	return jsoncodec.Encode(encoder, &transitionWire{
		Kind: t.kind, Consumed: &t.consumed, Effects: t.effects, Waits: t.waits, Output: t.output, Failure: t.failure,
	})
}

func (t *Transition) UnmarshalJSONFrom(decoder *jsontext.Decoder) error {
	wire, err := jsoncodec.Decode[transitionWire](decoder)
	if err != nil {
		return err
	}
	if wire.Consumed == nil {
		return ErrInvalidTransition
	}
	value, err := Transition{kind: wire.Kind, consumed: *wire.Consumed, effects: wire.Effects, waits: wire.Waits, output: wire.Output, failure: wire.Failure}.admit()
	if err != nil {
		return err
	}
	*t = value
	return nil
}

// equal compares the committed facts the wire form encodes; absent and empty
// effect or wait lists encode identically and are therefore the same.
func (t Transition) equal(other Transition) bool {
	return t.Valid() && other.Valid() && t.kind == other.kind && t.consumed == other.consumed &&
		slices.EqualFunc(t.effects, other.effects, Effect.Equal) &&
		slices.EqualFunc(t.waits, other.waits, Wait.equal) &&
		t.output.Equal(other.output) && t.failure == other.failure
}

type transitionWire struct {
	Kind     TransitionKind `json:"kind"`
	Consumed *uint32        `json:"consumed"`
	Effects  []Effect       `json:"effects,omitempty"`
	Waits    []Wait         `json:"waits,omitempty"`
	Output   Payload        `json:"output,omitzero"`
	Failure  Failure        `json:"failure,omitzero"`
}
