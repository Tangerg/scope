// Package child tracks the children a Strategy starts and how each one answers:
// with its exit, or with the rejection of its start.
package child

import (
	"encoding/json/jsontext"
	"errors"

	"github.com/Tangerg/scope/agent/internal/jsonwire"
	"github.com/Tangerg/scope/agent/internal/strategy/awaited"
	"github.com/Tangerg/scope/agent/run"
	"github.com/Tangerg/scope/jsonschema/jsoncodec"
)

// Invocation owns exactly one obligation: an open child whose answer its parent
// awaits, or that answer. A copy can advance independently: the value behind
// current is immutable, including across projections.
type Invocation struct {
	current obligation
}

var errInvalidObligation = errors.New("child: invalid obligation")

type obligation interface{ valid() bool }

// openChild is a child that has yet to answer. A snapshot stores only that it
// is open: the kernel owns its request and parent, the strategy owns its key. A
// decoded one has no id until Bind supplies them.
type openChild struct{ id run.ProcessID }

const openToken = "open"

type Exit struct {
	Termination run.Termination `json:"termination"`
}

type Rejection struct {
	Failure run.Failure `json:"rejection"`
}

// invocationWire embeds the two answers, so exactly one of their members is
// present. Both are exported only because JSON sets no unexported embedded field.
type invocationWire struct {
	*Exit
	*Rejection
}

func (o openChild) valid() bool {
	_, child := o.id.Parent()
	return child || o.id == run.ProcessID{}
}

func (e *Exit) valid() bool      { return e.Termination.Valid() }
func (r *Rejection) valid() bool { return r.Failure.Valid() }

// Start opens the child spec names under parent and returns its start Effect.
func Start(parent run.ProcessID, spec run.ChildSpec) (Invocation, run.Effect, error) {
	effect, err := run.NewChildStartEffect(spec)
	if err != nil {
		return Invocation{}, run.Effect{}, err
	}
	id, err := parent.Child(spec.Key)
	if err != nil {
		return Invocation{}, run.Effect{}, err
	}
	return Open(id), effect, nil
}

func Open(id run.ProcessID) Invocation { return Invocation{current: openChild{id: id}} }

func Exited(termination run.Termination) Invocation {
	return Invocation{current: &Exit{Termination: termination}}
}

func Rejected(failure run.Failure) Invocation {
	return Invocation{current: &Rejection{Failure: failure}}
}

// Process names the child while it is open.
func (i Invocation) Process() run.ProcessID {
	if open, ok := i.current.(openChild); ok {
		return open.id
	}
	return run.ProcessID{}
}

func (i Invocation) Termination() run.Termination {
	if exit, ok := i.current.(*Exit); ok {
		return exit.Termination
	}
	return run.Termination{}
}

func (i Invocation) Rejection() run.Failure {
	if rejection, ok := i.current.(*Rejection); ok {
		return rejection.Failure
	}
	return run.Failure{}
}

func (i Invocation) Valid() bool { return i.current != nil && i.current.valid() }

func (i Invocation) MarshalJSONTo(encoder *jsontext.Encoder) error {
	if !i.Valid() {
		return errInvalidObligation
	}
	switch current := i.current.(type) {
	case openChild:
		return encoder.WriteToken(jsontext.String(openToken))
	default:
		return jsoncodec.Encode(encoder, &current)
	}
}

func (i *Invocation) UnmarshalJSONFrom(decoder *jsontext.Decoder) error {
	if decoder.PeekKind() == jsontext.KindString {
		token, err := decoder.ReadToken()
		if err != nil {
			return err
		}
		if token.String() != openToken {
			return errInvalidObligation
		}
		i.current = openChild{}
		return nil
	}
	wire, err := jsoncodec.Decode[invocationWire](decoder)
	if err != nil {
		return err
	}
	if !jsonwire.ExactlyOne(wire.Exit != nil, wire.Rejection != nil) {
		return errInvalidObligation
	}
	var current obligation = wire.Exit
	if wire.Rejection != nil {
		current = wire.Rejection
	}
	if !current.valid() {
		return errInvalidObligation
	}
	i.current = current
	return nil
}

// Bind names a restored open child by its strategy's key. A child that has
// already answered needs no identity.
func (i *Invocation) Bind(parent run.ProcessID, key run.ChildKey) error {
	if !i.Valid() {
		return errInvalidObligation
	}
	if i.Done() {
		return nil
	}
	id, err := parent.Child(key)
	if err != nil {
		return err
	}
	*i = Open(id)
	return nil
}

// Restore binds a lone child, whose parent has no other work outstanding. Its
// answer would already have advanced the enclosing execution beyond this phase.
func (i *Invocation) Restore(point run.RestorePoint, key run.ChildKey) error {
	if i.Done() {
		return errInvalidObligation
	}
	if err := awaited.None(point, errInvalidObligation); err != nil {
		return err
	}
	return i.Bind(point.Process(), key)
}

func (i Invocation) Done() bool {
	switch i.current.(type) {
	case *Exit, *Rejection:
		return true
	default:
		return false
	}
}

// answer reads which child message answers, and how.
func answer(message run.Message) (run.ProcessID, Invocation) {
	switch value := message.(type) {
	case run.Exit:
		return value.Child, Exited(value.Termination)
	case run.StartRejection:
		return value.Child, Rejected(value.Failure)
	default:
		return run.ProcessID{}, Invocation{}
	}
}

// Accept applies message if it answers the open child.
func (i *Invocation) Accept(message run.Message) bool {
	id, answered := answer(message)
	if !id.Valid() || i.Process() != id {
		return false
	}
	*i = answered
	return true
}

// Outcome reads a finished invocation: the Output it completed with, or the
// Failure that denied one. A rejected start and a failed child carry their own.
// A child ended by a control has none, so its parent classifies that as
// controlled.
func (i Invocation) Outcome(controlled run.FailureClassification, subject string) (run.Payload, run.Failure) {
	if rejection := i.Rejection(); rejection.Valid() {
		return run.Payload{}, rejection
	}
	termination := i.Termination()
	if output, completed := termination.Output(); completed {
		return output, run.Failure{}
	}
	if failure, failed := termination.Failure(); failed {
		return run.Payload{}, failure
	}
	return run.Payload{}, controlled.Failure(Diagnostic(subject, termination))
}

// Diagnostic states how subject terminated without completing.
func Diagnostic(subject string, termination run.Termination) string {
	diagnostic := subject + " ended with " + termination.Status().String() + " (" + termination.Cause().String() + ")"
	if reason := termination.Reason(); reason != "" {
		diagnostic += ": " + reason
	}
	return diagnostic
}
