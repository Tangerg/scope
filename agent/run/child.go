package run

import (
	"encoding/json/jsontext"
	"errors"
	"fmt"
	"time"

	"github.com/Tangerg/scope/agent/internal/jsonwire"
	"github.com/Tangerg/scope/jsonschema/jsoncodec"
)

var (
	ErrInvalidChildStart   = errors.New("run: invalid child process start")
	ErrInvalidChildControl = errors.New("run: invalid child control")
)

type ProgramResolver interface {
	Resolve(ProgramRef) (Program[Payload, Payload], error)
}

// ChildBinding fixes the program and delegated resources before a strategy
// chooses a particular child identity and input.
type ChildBinding struct {
	Program      Program[Payload, Payload]
	Budget       Budget
	Capabilities CapabilitySet
}

func (c ChildBinding) Valid() bool { return c.Program.Valid() }

// MarshalJSONTo encodes the Program's reference and the delegated resources, so
// a parent declares the binding itself in its BindingConfig.Configuration.
func (c *ChildBinding) MarshalJSONTo(encoder *jsontext.Encoder) error {
	return jsoncodec.Encode(encoder, &struct {
		Program      ProgramRef    `json:"program"`
		Budget       Budget        `json:"budget"`
		Capabilities CapabilitySet `json:"capabilities"`
	}{c.Program.Ref(), c.Budget, c.Capabilities})
}

func (c ChildBinding) Spec(key ChildKey, input Payload) (ChildSpec, error) {
	if !c.Valid() {
		return ChildSpec{}, fmt.Errorf("%w: the binding has no Program", ErrInvalidChildStart)
	}
	if !key.Valid() || !input.Valid() {
		return ChildSpec{}, fmt.Errorf("%w: a key and an input are required", ErrInvalidChildStart)
	}
	input, err := c.Program.Descriptor().AdmitInput(input)
	if err != nil {
		return ChildSpec{}, err
	}
	return ChildSpec{
		Key: key, Program: c.Program.Ref(), Input: input,
		Budget: c.Budget, Capabilities: c.Capabilities,
	}, nil
}

type ChildSpec struct {
	Key          ChildKey      `json:"key"`
	Program      ProgramRef    `json:"program"`
	Input        Payload       `json:"input"`
	Budget       Budget        `json:"budget" jsonwire:"required"`
	Capabilities CapabilitySet `json:"capabilities" jsonwire:"required"`
}

func (c ChildSpec) Valid() bool { return c.Key.Valid() && c.Program.Valid() && c.Input.Valid() }

func (c ChildSpec) started(process ProcessID, at time.Time) Started {
	return Started{Process: process, Program: c.Program, Input: c.Input, Budget: c.Budget, Capabilities: c.Capabilities, At: at}
}

// Equal reports whether both specs start the same child: one key, Program,
// input and resource grant.
func (c ChildSpec) Equal(other ChildSpec) bool {
	return c.Key == other.Key && c.Program == other.Program && c.Budget == other.Budget &&
		c.Capabilities.Equal(other.Capabilities) && c.Input.Equal(other.Input)
}

func (c *ChildSpec) effectWire() effectWire { return effectWire{ChildStart: c} }

func (c *ChildSpec) equalOperation(other effectOperation) bool {
	start, ok := other.(*ChildSpec)
	return ok && c.Equal(*start)
}

func (c *ChildSpec) UnmarshalJSON(data []byte) error {
	type wire ChildSpec
	value, err := jsonwire.Decode[wire](data)
	if err != nil {
		return err
	}
	candidate := ChildSpec(value)
	if !candidate.Valid() {
		return ErrInvalidChildStart
	}
	*c = candidate
	return nil
}

func NewChildStartEffect(spec ChildSpec) (Effect, error) {
	if !spec.Valid() {
		return Effect{}, fmt.Errorf("%w: a key, a Program and an input are required", ErrInvalidChildStart)
	}
	return Effect{operation: &spec}, nil
}

// NewChildSignalEffect delivers signal to a direct child, under the same rule
// for an undecided start as [NewChildCancelEffect].
func NewChildSignalEffect(child ProcessID, signal Signal) (Effect, error) {
	return (&childSignal{Child: child, Signal: signal}).effect()
}

func (c *childSignal) effect() (Effect, error) {
	if !c.Child.Valid() || !c.Signal.Valid() {
		return Effect{}, fmt.Errorf("%w: a child and a Signal are required", ErrInvalidChildControl)
	}
	return Effect{operation: c}, nil
}

// NewChildCancelEffect cancels a direct child. The child's start may still be
// undecided, even declared by the same Step; the cancellation applies once the
// start is decided.
func NewChildCancelEffect(child ProcessID, reason string) (Effect, error) {
	return (&childCancellation{Child: child, Reason: reason}).effect()
}

func (c *childCancellation) effect() (Effect, error) {
	if !c.Child.Valid() || !ValidTerminationReason(c.Reason) {
		return Effect{}, fmt.Errorf("%w: a child and a termination reason are required", ErrInvalidChildControl)
	}
	return Effect{operation: c}, nil
}

type childSignal struct {
	Child  ProcessID `json:"child"`
	Signal Signal    `json:"signal"`
}

func (c *childSignal) effectWire() effectWire { return effectWire{ChildSignal: c} }

func (c *childSignal) equalOperation(other effectOperation) bool {
	signal, ok := other.(*childSignal)
	return ok && c.Child == signal.Child && c.Signal.equal(signal.Signal)
}

type childCancellation struct {
	Child  ProcessID `json:"child"`
	Reason string    `json:"reason"`
}

func (c *childCancellation) effectWire() effectWire { return effectWire{ChildCancel: c} }

func (c *childCancellation) equalOperation(other effectOperation) bool {
	cancel, ok := other.(*childCancellation)
	return ok && *c == *cancel
}
