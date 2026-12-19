package child

import (
	"context"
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

func (i *Invocation) UnmarshalJSON(data []byte) error {
	wire, err := jsonwire.Decode[invocationWire](data)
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

// Accept applies message to the invocation it answers.
func (i *Invocation) Accept(message run.Message) (bool, error) {
	switch value := message.(type) {
	case run.Completion:
		request, ok := i.current.(*StartRequest)
		if !ok || value.Effect != request.ID {
			return false, nil
		}
		child, rejection, err := value.Outcome.ChildStartResult()
		if err != nil {
			return false, fmt.Errorf("%w: %w", ErrInvalidMessage, err)
		}
		if !child.Valid() {
			*i = Rejected(rejection)
			return true, nil
		}
		if parent, _ := child.Parent(); parent != request.ID.Process {
			return false, ErrInvalidMessage
		}
		*i = Running(child)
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

// Batch views the child starts declared by one Step in Effect order.
// At addresses the owning strategy's storage, including when it keeps
// candidate metadata beside each invocation.
type Batch struct {
	Size int
	At   func(position int) *Invocation
}

// Accept returns the matching position, or -1 for an unrelated message.
// A completion names its slot, but only the full request ID can settle it.
// Exits name a running Process and carry no declaration index.
func (b Batch) Accept(message run.Message) (int, error) {
	switch value := message.(type) {
	case run.Completion:
		if uint64(value.Effect.Index) >= uint64(b.Size) {
			return -1, nil
		}
		position := int(value.Effect.Index)
		if accepted, err := b.At(position).Accept(message); !accepted {
			return -1, err
		}
		return position, nil
	case run.Exit:
		for position := range b.Size {
			if b.At(position).acceptExit(&value) {
				return position, nil
			}
		}
	}
	return -1, nil
}

// Parent checks the batch as one declaration: each unanswered child start sits at its
// own Effect index within one Step, each started child carries the key
// expected at its position, and all share one parent. It returns that parent,
// or zero when no invocation has reached the Runtime yet.
func (b Batch) Parent(ctx context.Context, expectedKey func(position int) (run.ChildKey, error)) (run.ProcessID, error) {
	var parent run.ProcessID
	var step uint64
	for position := range b.Size {
		if err := ctx.Err(); err != nil {
			return run.ProcessID{}, err
		}
		current, declared, err := b.At(position).declaration(position, expectedKey)
		if err != nil {
			return run.ProcessID{}, err
		}
		if current.Valid() {
			if parent.Valid() && parent != current {
				return run.ProcessID{}, errInvalidBatch
			}
			parent = current
		}
		if declared != 0 {
			if step != 0 && step != declared {
				return run.ProcessID{}, errInvalidBatch
			}
			step = declared
		}
	}
	return parent, nil
}

var errInvalidBatch = errors.New("child: invocations do not form one declared batch")
