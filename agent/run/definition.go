package run

import (
	"context"
	"time"
)

// Definition and Execution perform no external I/O. Their inputs contain every
// fact needed to replay a Step, including the time, so any other clock,
// randomness and Host context values must not influence a transition. Each
// restored transition is checked against its log.
// The Runtime calls Start only with input that satisfies the Descriptor's input
// schema, so Start validates only what that schema cannot express. Until its
// first Step commits, a process is nothing but that input: recovery starts it
// again and calls Restore only for a process that has progress to resume.
type Definition interface {
	// Descriptor supplies the contract at bind time. The resulting Program owns it.
	Descriptor() Descriptor
	Start(input Payload) (Execution, error)
	Restore(ctx context.Context, point RestorePoint) (Execution, error)
}

// RestorePoint joins Strategy state to the facts the log already owns: the
// Input its process started with, which Start has admitted, and the Effects
// awaiting consumption. State records only what the committed Steps changed.
type RestorePoint struct {
	Input   Payload
	State   ExecutionState
	process ProcessID
	pending []EffectCheckpoint
	inbox   Inbox
}

// Process identifies the owner of a checkpoint, including one with no pending
// Effects.
func (r RestorePoint) Process() ProcessID { return r.process }

// Effects visits the operations answered by a Completion: those pending
// (including Unknown) in declaration order, then the Completions still queued
// in delivery order. Each identity occurs once, so a Strategy can bind a single
// outstanding request without persisting another copy of its identity. A child
// start is absent: its answer names the child, which the Strategy's key fixes.
func (r RestorePoint) Effects(yield func(EffectID) bool) {
	for _, pending := range r.pending {
		if !pending.Effect.startsChild() && !yield(pending.Position.ID(r.process)) {
			return
		}
	}
	for _, message := range r.inbox.All {
		if completion, ok := message.(Completion); ok && !yield(completion.Effect) {
			return
		}
	}
}

// ResolutionValidator checks a definite outcome that replaces an Unknown
// against the original dispatcher Effect and its last unknown result.
// The Runtime checks both host and redispatched resolutions before committing
// them and again on log replay. operand is the value an [OperandSource] gave
// the Effect, or nil once its process has terminated.
// Validation must be deterministic, bounded, and free of I/O and side effects.
type ResolutionValidator interface {
	ValidateResolution(effect Effect, operand any, unknown, resolution Settlement) error
}

// OperandSource lets an Execution hand its Dispatcher the input it already
// holds, so the Effect payload can record only what changed. The Runtime asks
// once per dispatcher Effect, after the Step that declares it and after Restore,
// and never while a Step runs. The value stays in this process: it is neither
// recorded nor compared, so it must be immutable and follow from the state.
// An Effect that may repeat must have its operand after Restore as well, and an
// Execution that wraps another must forward this method.
type OperandSource interface {
	Operand(effect EffectID) any
}

// Execution is single-use past a failure: once Step or Snapshot returns an
// error, or Step returns a Transition the Runtime rejects, the Runtime ends the
// Process and never calls either on that Execution again. Step may therefore
// mutate its state before it fails; it needs no rollback. A Complete, Fail or
// Terminate Transition is likewise the Execution's last: its state is never stepped,
// snapshotted or restored again, so an Execution records no finished phase.
// Snapshot follows a committed Step, so it records no unstarted phase either.
type Execution interface {
	Step(ctx context.Context, turn Turn) (Transition, error)
	Snapshot() (ExecutionState, error)
}

// Turn is what the Runtime delivers to one Step. A delivered Turn is Valid:
// its Signals were admitted and everything else was committed, so
// a Step checks only that each message answers something it awaits.
type Turn struct {
	Process ProcessID
	Step    uint64
	// At is when the Step started and the only clock it may read. It follows the
	// writer's wall clock, so a clock change or another writer can move it back.
	At       time.Time
	Messages Inbox
	// RequestedTermination is what the process has been asked to end with. It
	// stays zero unless the Program declares a TerminationGrace, and once set it
	// is in every later Turn. The process may still declare Effects, start
	// children and yield. It ends itself with [Terminate], or with [Complete] or
	// [Fail] when it has an outcome of its own. Until then its children run on:
	// it alone cancels them.
	RequestedTermination Termination
}

// EffectID is the identity the Runtime gives the Effect at index in the
// Transition this Step returns. A Step that records an Effect's identity in
// its state names it here before the Runtime commits it.
func (t Turn) EffectID(index uint32) EffectID {
	return EffectID{Process: t.Process, Step: t.Step, Index: index}
}

// NextEffectID is the identity of the Effect a Step appends after effects.
func (t Turn) NextEffectID(effects []Effect) EffectID {
	return t.EffectID(uint32(len(effects)))
}

func (t Turn) Valid() bool {
	return t.Process.Valid() && t.Step != 0 && !t.At.IsZero()
}
