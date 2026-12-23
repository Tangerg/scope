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
	Program Program[Payload, Payload]
	// Timeout ends the child as timed out once it has run this long, as the
	// Deadline of a [StartRequest] ends a root. Zero sets none.
	Timeout      time.Duration
	Budget       Budget
	Capabilities CapabilitySet
}

func (c ChildBinding) Valid() bool { return c.Program.Valid() && c.Timeout >= 0 }

// MarshalJSONTo encodes the Program's reference and the delegated resources, so
// a parent declares the binding itself in its BindingConfig.Configuration.
func (c *ChildBinding) MarshalJSONTo(encoder *jsontext.Encoder) error {
	return jsoncodec.Encode(encoder, &struct {
		Program      ProgramRef    `json:"program"`
		TimeoutNS    int64         `json:"timeout_ns,omitzero"`
		Budget       Budget        `json:"budget"`
		Capabilities CapabilitySet `json:"capabilities"`
	}{c.Program.Ref(), c.Timeout.Nanoseconds(), c.Budget, c.Capabilities})
}

func (c ChildBinding) Spec(key ChildKey, input Payload) (ChildSpec, error) {
	if !c.Valid() {
		return ChildSpec{}, fmt.Errorf("%w: a binding requires a Program and a Timeout that is not negative", ErrInvalidChildStart)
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
		Timeout: c.Timeout, Budget: c.Budget, Capabilities: c.Capabilities,
	}, nil
}

type ChildSpec struct {
	Key          ChildKey
	Program      ProgramRef
	Input        Payload
	Timeout      time.Duration
	Budget       Budget
	Capabilities CapabilitySet
}

func (c ChildSpec) Valid() bool {
	return c.Key.Valid() && c.Program.Valid() && c.Input.Valid() && c.Timeout >= 0
}

func (c ChildSpec) started(process ProcessID, at time.Time) Started {
	started := Started{Process: process, Program: c.Program, Input: c.Input, Budget: c.Budget, Capabilities: c.Capabilities, At: at}
	if c.Timeout != 0 {
		started.Deadline = at.Add(c.Timeout)
	}
	return started
}

// Equal reports whether both specs start the same child: one key, Program,
// input, Timeout and resource grant.
func (c ChildSpec) Equal(other ChildSpec) bool {
	return c.Key == other.Key && c.Program == other.Program && c.Timeout == other.Timeout && c.Budget == other.Budget &&
		c.Capabilities.Equal(other.Capabilities) && c.Input.Equal(other.Input)
}

func (c *ChildSpec) effectWire() effectWire { return effectWire{ChildStart: c} }

func (c *ChildSpec) equalOperation(other effectOperation) bool {
	start, ok := other.(*ChildSpec)
	return ok && c.Equal(*start)
}

func (c *ChildSpec) MarshalJSONTo(encoder *jsontext.Encoder) error {
	return jsoncodec.Encode(encoder, &childSpecWire{
		Key: c.Key, Program: c.Program, Input: c.Input,
		TimeoutNS: c.Timeout.Nanoseconds(), Budget: c.Budget, Capabilities: c.Capabilities,
	})
}

func (c *ChildSpec) UnmarshalJSON(data []byte) error {
	wire, err := jsonwire.Decode[childSpecWire](data)
	if err != nil {
		return err
	}
	candidate := ChildSpec{
		Key: wire.Key, Program: wire.Program, Input: wire.Input,
		Timeout: time.Duration(wire.TimeoutNS), Budget: wire.Budget, Capabilities: wire.Capabilities,
	}
	if !candidate.Valid() {
		return ErrInvalidChildStart
	}
	*c = candidate
	return nil
}

func (ChildSpec) JSONSchemaModel() any { return childSpecWire{} }

type childSpecWire struct {
	Key          ChildKey      `json:"key"`
	Program      ProgramRef    `json:"program"`
	Input        Payload       `json:"input"`
	TimeoutNS    int64         `json:"timeout_ns,omitzero"`
	Budget       Budget        `json:"budget" jsonwire:"required"`
	Capabilities CapabilitySet `json:"capabilities" jsonwire:"required"`
}

func NewChildStartEffect(spec ChildSpec) (Effect, error) {
	if !spec.Valid() {
		return Effect{}, fmt.Errorf("%w: a key, a Program, an input and a Timeout that is not negative are required", ErrInvalidChildStart)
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
// start is decided. A child that already ended keeps its outcome. The Step that
// learns how the child ended has the Completion too, if no earlier one had.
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
