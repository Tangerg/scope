package child

import (
	"context"
	"errors"
	"fmt"

	"github.com/Tangerg/scope/agent/internal/jsonwire"
	"github.com/Tangerg/scope/agent/run"
)

// ErrInvalidMessage is a child protocol violation: a message that answers the
// pending invocation but cannot be applied to it. It carries one Failure
// classification, so every strategy reports the violation identically
// whether or not the strategy adds its own context.
var ErrInvalidMessage = run.NewClassifiedError(run.FailureKindContract, "strategy.child.message_invalid", "child: message does not answer the pending invocation")

// Invocation retains only the outstanding obligation. The runtime owns child
// membership; replacing one variant discards facts the next variant supersedes.
// Start, Accept and decoding are its only sources, and each leaves exactly one
// valid obligation. A member absent from a record never reaches the decoder,
// so a holder of a value Invocation checks Valid when it restores one.
type Invocation struct {
	Request     *run.EffectID    `json:"request,omitzero"`
	Process     *run.ProcessID   `json:"process,omitzero"`
	Termination *run.Termination `json:"termination,omitzero"`
	Rejection   *run.Failure     `json:"rejection,omitzero"`
}

// Start prepares the child start Effect the Runtime will commit as request.
func Start(request run.EffectID, spec run.ChildSpec) (Invocation, run.Effect, error) {
	effect, err := run.NewChildStartEffect(spec)
	if err != nil {
		return Invocation{}, run.Effect{}, err
	}
	return Invocation{Request: &request}, effect, nil
}

func (i Invocation) Valid() bool {
	count := 0
	if i.Request != nil {
		if !i.Request.Valid() {
			return false
		}
		count++
	}
	if i.Process != nil {
		_, hasParent := i.Process.Parent()
		if !i.Process.Valid() || !hasParent {
			return false
		}
		count++
	}
	if i.Termination != nil {
		if !i.Termination.Valid() {
			return false
		}
		count++
	}
	if i.Rejection != nil {
		if !i.Rejection.Valid() {
			return false
		}
		count++
	}
	return count == 1
}

// UnmarshalJSON admits only an invocation in exactly one state, so a restored
// strategy can never hold a contradictory obligation.
func (i *Invocation) UnmarshalJSON(data []byte) error {
	type wire Invocation
	decoded, err := jsonwire.Decode[wire](data)
	if err != nil {
		return err
	}
	if !Invocation(decoded).Valid() {
		return errors.New("child: invocation must hold exactly one valid obligation")
	}
	*i = Invocation(decoded)
	return nil
}

func (i Invocation) Done() bool { return i.Termination != nil || i.Rejection != nil }

// Accept applies message to the invocation it answers.
func (i *Invocation) Accept(message run.Message) (bool, error) {
	switch value := message.(type) {
	case run.Completion:
		if i.Request == nil || value.Effect != *i.Request {
			return false, nil
		}
		child, rejection, err := value.Outcome.ChildStartResult()
		if err != nil {
			return false, fmt.Errorf("%w: %w", ErrInvalidMessage, err)
		}
		if !child.Valid() {
			*i = Invocation{Rejection: &rejection}
			return true, nil
		}
		if parent, _ := child.Parent(); parent != i.Request.Process {
			return false, ErrInvalidMessage
		}
		*i = Invocation{Process: &child}
		return true, nil
	case run.Exit:
		return i.acceptExit(value), nil
	default:
		return false, nil
	}
}

func (i *Invocation) acceptExit(exit run.Exit) bool {
	if i.Process == nil || exit.Child != *i.Process {
		return false
	}
	*i = Invocation{Termination: new(exit.Termination)}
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
	switch {
	case i.Request != nil:
		if uint64(i.Request.Index) != uint64(position) {
			return run.ProcessID{}, 0, errInvalidBatch
		}
		return i.Request.Process, i.Request.Step, nil
	case i.Process != nil:
		key, _ := i.Process.Key()
		expected, err := expectedKey(position)
		if err != nil || key != expected {
			return run.ProcessID{}, 0, errInvalidBatch
		}
		parent, _ := i.Process.Parent()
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
			if b.At(position).acceptExit(value) {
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
