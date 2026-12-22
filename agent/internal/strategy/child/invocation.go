package child

import (
	"context"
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

// openChild carries a live projection. A snapshot stores only that the child is
// open: the kernel owns its request and parent, the strategy owns its key. A
// decoded one has no id until Bind supplies them.
type openChild struct{ id run.ProcessID }

const openToken = "open"

type ChildExit struct {
	Outcome run.Termination `json:"termination"`
}

type StartRejection struct {
	Failure run.Failure `json:"rejection"`
}

type invocationWire struct {
	*ChildExit
	*StartRejection
}

func (o openChild) valid() bool {
	_, child := o.id.Parent()
	return child || o.id.IsZero()
}

func (c *ChildExit) valid() bool      { return c.Outcome.Valid() }
func (s *StartRejection) valid() bool { return s.Failure.Valid() }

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

func Exited(outcome run.Termination) Invocation {
	return Invocation{current: &ChildExit{Outcome: outcome}}
}

func Rejected(failure run.Failure) Invocation {
	return Invocation{current: &StartRejection{Failure: failure}}
}

// Process names the child while it is open.
func (i Invocation) Process() run.ProcessID {
	if open, ok := i.current.(openChild); ok {
		return open.id
	}
	return run.ProcessID{}
}

func (i Invocation) Termination() run.Termination {
	if exit, ok := i.current.(*ChildExit); ok {
		return exit.Outcome
	}
	return run.Termination{}
}

func (i Invocation) Rejection() run.Failure {
	if rejection, ok := i.current.(*StartRejection); ok {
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
	if !jsonwire.ExactlyOne(wire.ChildExit != nil, wire.StartRejection != nil) {
		return errInvalidObligation
	}
	var current obligation = wire.ChildExit
	if wire.StartRejection != nil {
		current = wire.StartRejection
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
	case *ChildExit, *StartRejection:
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
	case run.Rejection:
		return value.Child, Rejected(value.Failure)
	default:
		return run.ProcessID{}, Invocation{}
	}
}

// Accept applies message if it answers the open child.
func (i *Invocation) Accept(message run.Message) bool {
	id, answered := answer(message)
	return i.settle(id, answered)
}

func (i *Invocation) settle(id run.ProcessID, answered Invocation) bool {
	if !id.Valid() || i.Process() != id {
		return false
	}
	*i = answered
	return true
}

// Advance applies the message that answers a lone child and returns how many
// it consumed. Later messages belong to whatever follows.
func (i *Invocation) Advance(messages run.Inbox, invalidProtocol error) (uint32, error) {
	if messages.Len() == 0 {
		return 0, nil
	}
	if !i.Accept(messages.At(0)) {
		return 0, invalidProtocol
	}
	return 1, nil
}

// Outcome reads a finished invocation: the Output it completed with, or the
// Failure that denied one. A rejected start and a failed child carry their own.
// A child ended by a control has none, so its parent classifies that under code.
func (i Invocation) Outcome(code, subject string) (run.Payload, *run.Failure, error) {
	switch current := i.current.(type) {
	case *StartRejection:
		return run.Payload{}, &current.Failure, nil
	case *ChildExit:
		if output, completed := current.Outcome.Output(); completed {
			return output, nil, nil
		}
		if failure, failed := current.Outcome.Failure(); failed {
			return run.Payload{}, &failure, nil
		}
		failure, err := run.NewFailure(run.FailureKindExternal, code, Ended(subject, current.Outcome))
		return run.Payload{}, &failure, err
	default:
		return run.Payload{}, nil, errInvalidObligation
	}
}

// Ended states how subject terminated without completing.
func Ended(subject string, termination run.Termination) string {
	diagnostic := subject + " ended with " + termination.Status().String() + " (" + termination.Cause().String() + ")"
	if reason := termination.Reason(); reason != "" {
		diagnostic += ": " + reason
	}
	return diagnostic
}

// Group is the children one strategy awaits together, in its own order.
type Group []Invocation

// Accept applies message to the open child it answers and returns the child's
// position, or -1 for a message that answers none of them.
func (g Group) Accept(message run.Message) int {
	id, answered := answer(message)
	for position := range g {
		if g[position].settle(id, answered) {
			return position
		}
	}
	return -1
}

func (g Group) Done() bool {
	for _, invocation := range g {
		if !invocation.Done() {
			return false
		}
	}
	return true
}

// Bind names every open child of a restored group by the strategy's keys.
func (g Group) Bind(ctx context.Context, parent run.ProcessID, key func(position int) (run.ChildKey, error)) error {
	for position := range g {
		if err := ctx.Err(); err != nil {
			return err
		}
		if g[position].Done() {
			continue
		}
		child, err := key(position)
		if err != nil {
			return err
		}
		if err := g[position].Bind(parent, child); err != nil {
			return err
		}
	}
	return nil
}
