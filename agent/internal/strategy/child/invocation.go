package child

import (
	"encoding/json/jsontext"
	"errors"
	"fmt"

	"github.com/Tangerg/scope/agent/internal/jsonwire"
	"github.com/Tangerg/scope/agent/internal/strategy/awaited"
	"github.com/Tangerg/scope/agent/run"
	"github.com/Tangerg/scope/jsonschema/jsoncodec"
)

// ErrInvalidMessage is a child protocol violation: a message that answers the
// pending invocation but cannot be applied to it. It carries one Failure
// classification, so every strategy reports the violation identically
// whether or not the strategy adds its own context.
var ErrInvalidMessage = run.NewClassifiedError(run.FailureKindContract, "strategy.child.message_invalid", "child: message does not answer the pending invocation")

// Invocation owns exactly one obligation. A copy can advance independently:
// the value behind current is immutable, including across projections.
type Invocation struct {
	current obligation
}

var errInvalidObligation = errors.New("child: invalid obligation")

type obligation interface{ valid() bool }

// Active identities are live projections. A snapshot stores the phase only:
// the kernel owns the request and parent, the strategy owns the child key.
type singleStart struct {
	id  run.EffectID
	key run.ChildKey
}

type runningChild struct{ id run.ProcessID }

// A decoded phase can round-trip without an identity. A batch routes starting
// slots by index. Lone starts and running children bind their own identities.
type activePhase string

const (
	starting activePhase = "starting"
	running  activePhase = "running"
)

func (a activePhase) valid() bool { return a == starting || a == running }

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

func (s *singleStart) valid() bool { return s.id.Valid() && s.key.Valid() }

func (r *runningChild) valid() bool {
	_, child := r.id.Parent()
	return child
}

func (c *ChildExit) valid() bool      { return c.Outcome.Valid() }
func (s *StartRejection) valid() bool { return s.Failure.Valid() }

// Pending is a slot in a declaration whose owner routes completions by index.
func Pending() Invocation { return Invocation{current: starting} }

func single(id run.EffectID, key run.ChildKey) Invocation {
	return Invocation{current: &singleStart{id: id, key: key}}
}

func Running(id run.ProcessID) Invocation { return Invocation{current: &runningChild{id: id}} }

func Exited(outcome run.Termination) Invocation {
	return Invocation{current: &ChildExit{Outcome: outcome}}
}

func Rejected(failure run.Failure) Invocation {
	return Invocation{current: &StartRejection{Failure: failure}}
}

func (i Invocation) Process() run.ProcessID {
	if process, ok := i.current.(*runningChild); ok {
		return process.id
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

// Start prepares the child start Effect the Runtime will commit as request.
func Start(request run.EffectID, spec run.ChildSpec) (Invocation, run.Effect, error) {
	effect, err := run.NewChildStartEffect(spec)
	if err != nil {
		return Invocation{}, run.Effect{}, err
	}
	return single(request, spec.Key), effect, nil
}

func (i Invocation) Valid() bool { return i.current != nil && i.current.valid() }

func (i Invocation) MarshalJSONTo(encoder *jsontext.Encoder) error {
	if !i.Valid() {
		return errInvalidObligation
	}
	switch current := i.current.(type) {
	case activePhase:
		return encoder.WriteToken(jsontext.String(string(current)))
	case *singleStart:
		return encoder.WriteToken(jsontext.String(string(starting)))
	case *runningChild:
		return encoder.WriteToken(jsontext.String(string(running)))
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
		switch activePhase(token.String()) {
		case starting:
			i.current = starting
		case running:
			i.current = running
		default:
			return errInvalidObligation
		}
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

// Starting is also available between decoding the phase and binding its request.
func (i Invocation) Starting() bool {
	_, ok := i.current.(*singleStart)
	return ok || i.current == starting
}

// BindRunning derives the child from the strategy's key and the owner
// of the checkpoint. Start identities belong to the enclosing declaration.
func (i *Invocation) BindRunning(parent run.ProcessID, key run.ChildKey) error {
	if i.current != running {
		return errInvalidObligation
	}
	process, err := parent.Child(key)
	if err != nil {
		return err
	}
	*i = Running(process)
	return nil
}

// RestoreSingle binds a lone child. Its terminal result would already have
// advanced the enclosing execution beyond this phase.
func (i *Invocation) RestoreSingle(point run.RestorePoint, key run.ChildKey) error {
	if i.current == starting {
		id, err := awaited.Single(point, errInvalidBatch)
		if err != nil {
			return err
		}
		*i = single(id, key)
		return nil
	}
	if err := awaited.None(point, errInvalidBatch); err != nil {
		return err
	}
	return i.BindRunning(point.Process(), key)
}

func (i Invocation) Done() bool {
	switch i.current.(type) {
	case *ChildExit, *StartRejection:
		return true
	default:
		return false
	}
}

// AcceptStart admits the outcome after the caller has matched a start request.
// It binds the child to its parent even for strategies with their own call slots.
func AcceptStart(completion run.Completion, expected run.ChildKey) (Invocation, error) {
	process, rejection, err := completion.Outcome.ChildStartResult()
	if err != nil {
		return Invocation{}, fmt.Errorf("%w: %w", ErrInvalidMessage, err)
	}
	if rejection.Valid() {
		return Rejected(rejection), nil
	}
	if parent, _ := process.Parent(); parent != completion.Effect.Process {
		return Invocation{}, ErrInvalidMessage
	}
	if actual, _ := process.Key(); actual != expected {
		return Invocation{}, ErrInvalidMessage
	}
	return Running(process), nil
}

// Confirm advances the start already matched by a declaration's owner.
func (i *Invocation) Confirm(completion run.Completion, key run.ChildKey) (bool, error) {
	if i.current != starting {
		return false, nil
	}
	return i.acceptStart(completion, key)
}

func (i *Invocation) acceptStart(completion run.Completion, key run.ChildKey) (bool, error) {
	next, err := AcceptStart(completion, key)
	if err != nil {
		return false, err
	}
	*i = next
	return true, nil
}

// Accept applies a single start receipt or the exit of a running child.
func (i *Invocation) Accept(message run.Message) (bool, error) {
	switch value := message.(type) {
	case run.Completion:
		request, ok := i.current.(*singleStart)
		if !ok || value.Effect != request.id {
			return false, nil
		}
		return i.acceptStart(value, request.key)
	case run.Exit:
		return i.acceptExit(&value), nil
	default:
		return false, nil
	}
}

// Advance applies a lone child's messages up to the one that finishes it and
// returns how many it consumed. Later messages belong to whatever follows.
func (i *Invocation) Advance(messages run.Inbox, invalidProtocol error) (uint32, error) {
	var consumed uint32
	for _, message := range messages.All {
		accepted, err := i.Accept(message)
		if err != nil {
			return 0, err
		}
		if !accepted {
			return 0, invalidProtocol
		}
		consumed++
		if i.Done() {
			break
		}
	}
	return consumed, nil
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

func (i *Invocation) acceptExit(exit *run.Exit) bool {
	process, ok := i.current.(*runningChild)
	if !ok || exit.Child != process.id {
		return false
	}
	*i = Exited(exit.Termination)
	return true
}
