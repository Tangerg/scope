package child

import (
	"encoding/json/jsontext"
	"errors"
	"fmt"

	"github.com/Tangerg/scope/agent/internal/jsonwire"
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

// JSON needs exported embedded pointers to allocate only the selected
// shape during decoding. The same shape encodes directly on a snapshot.
// Only Invocation can replace its private obligation.
type StartRequest struct {
	ID run.EffectID `json:"request"`
}

type RunningChild struct {
	ID run.ProcessID `json:"process"`
}

type ChildExit struct {
	Outcome run.Termination `json:"termination"`
}

type StartRejection struct {
	Failure run.Failure `json:"rejection"`
}

type invocationWire struct {
	*StartRequest
	*RunningChild
	*ChildExit
	*StartRejection
}

func (s *StartRequest) valid() bool { return s.ID.Valid() }

func (r *RunningChild) valid() bool {
	_, child := r.ID.Parent()
	return child
}

func (c *ChildExit) valid() bool      { return c.Outcome.Valid() }
func (s *StartRejection) valid() bool { return s.Failure.Valid() }

func Pending(id run.EffectID) Invocation  { return Invocation{current: &StartRequest{ID: id}} }
func Running(id run.ProcessID) Invocation { return Invocation{current: &RunningChild{ID: id}} }

func Exited(outcome run.Termination) Invocation {
	return Invocation{current: &ChildExit{Outcome: outcome}}
}

func Rejected(failure run.Failure) Invocation {
	return Invocation{current: &StartRejection{Failure: failure}}
}

func (i Invocation) Request() run.EffectID {
	if request, ok := i.current.(*StartRequest); ok {
		return request.ID
	}
	return run.EffectID{}
}

func (i Invocation) Process() run.ProcessID {
	if process, ok := i.current.(*RunningChild); ok {
		return process.ID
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
	return Pending(request), effect, nil
}

func (i Invocation) Valid() bool { return i.current != nil && i.current.valid() }

func (i Invocation) MarshalJSONTo(encoder *jsontext.Encoder) error {
	if !i.Valid() {
		return errInvalidObligation
	}
	return jsoncodec.Encode(encoder, &i.current)
}

func (i *Invocation) UnmarshalJSONFrom(decoder *jsontext.Decoder) error {
	wire, err := jsoncodec.Decode[invocationWire](decoder)
	if err != nil {
		return err
	}
	if !jsonwire.ExactlyOne(wire.StartRequest != nil, wire.RunningChild != nil, wire.ChildExit != nil, wire.StartRejection != nil) {
		return errors.New("child: invocation must hold exactly one obligation")
	}
	var current obligation
	switch {
	case wire.StartRequest != nil:
		current = wire.StartRequest
	case wire.RunningChild != nil:
		current = wire.RunningChild
	case wire.ChildExit != nil:
		current = wire.ChildExit
	default:
		current = wire.StartRejection
	}
	if !current.valid() {
		return errInvalidObligation
	}
	i.current = current
	return nil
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
func AcceptStart(completion run.Completion) (Invocation, error) {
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
	return Running(process), nil
}

// Accept applies message to the invocation it answers.
func (i *Invocation) Accept(message run.Message) (bool, error) {
	switch value := message.(type) {
	case run.Completion:
		request, ok := i.current.(*StartRequest)
		if !ok || value.Effect != request.ID {
			return false, nil
		}
		next, err := AcceptStart(value)
		if err != nil {
			return false, err
		}
		*i = next
		return true, nil
	case run.Exit:
		return i.acceptExit(&value), nil
	default:
		return false, nil
	}
}

func (i *Invocation) acceptExit(exit *run.Exit) bool {
	process, ok := i.current.(*RunningChild)
	if !ok || exit.Child != process.ID {
		return false
	}
	*i = Exited(exit.Termination)
	return true
}

// ValidateSingle checks a lone pending start or running child.
func (i Invocation) ValidateSingle(expectedKey func() (run.ChildKey, error)) error {
	if i.Done() {
		return errInvalidBatch
	}
	_, _, err := i.declaration(0, func(int) (run.ChildKey, error) { return expectedKey() })
	return err
}

// Only unanswered starts retain their declaration Step. A running child
// retains the parent and key instead. A result retains neither.
func (i Invocation) declaration(position int, expectedKey func(int) (run.ChildKey, error)) (run.ProcessID, uint64, error) {
	if !i.Valid() {
		return run.ProcessID{}, 0, errInvalidBatch
	}
	switch value := i.current.(type) {
	case *StartRequest:
		if uint64(value.ID.Index) != uint64(position) {
			return run.ProcessID{}, 0, errInvalidBatch
		}
		return value.ID.Process, value.ID.Step, nil
	case *RunningChild:
		key, _ := value.ID.Key()
		expected, err := expectedKey(position)
		if err != nil || key != expected {
			return run.ProcessID{}, 0, errInvalidBatch
		}
		parent, _ := value.ID.Parent()
		return parent, 0, nil
	default:
		return run.ProcessID{}, 0, nil
	}
}
