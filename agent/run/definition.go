package run

import (
	"context"
	"time"
)

// Definition starts and restores the Executions of a Program. Its methods and
// those of Execution do no I/O and depend only on their arguments: not on
// another clock, on randomness, or on values of the context. Recovery runs
// Steps again and compares each Transition with the log.
//
// Start receives only input that satisfies the Descriptor's input schema.
// Recovery calls Start again for a process without a committed Step and Restore
// for any other.
type Definition interface {
	// Descriptor is called once, by [Build.Bind].
	Descriptor() Descriptor
	Start(input Payload) (Execution, error)
	Restore(ctx context.Context, point RestorePoint) (Execution, error)
}

// RestorePoint is where Restore resumes a process. State is the last Snapshot
// of an Execution of the same Program.
type RestorePoint struct {
	Process ProcessID
	Input   Payload
	State   ExecutionState
}

// ResolutionValidator is a Definition that can reject the definite outcome of
// an Unknown Effect, whether a Host or another dispatch supplies it. Unknown is
// the last Unknown outcome. Operand is what an [OperandSource] gave the Effect,
// or nil if the process has ended. The method is bounded and has no side
// effects.
type ResolutionValidator interface {
	ValidateResolution(effect Effect, operand any, unknown, resolution Settlement) error
}

// OperandSource is an Execution that passes values to its Dispatcher without
// recording them. The Runtime asks for the Operand of each dispatcher Effect
// after the Step that declares it and after Restore, never during a Step. The
// value is immutable and follows from the state of the Execution, also after
// Restore for an Effect that may be dispatched again. An Execution that wraps
// another forwards Operand.
type OperandSource interface {
	Operand(effect EffectID) any
}

// Execution is the state of one process between Steps. The Runtime makes one
// call at a time. After an error, a Transition the Runtime rejects, or one that
// ends the process, it makes no further call, so a failed Step need not undo
// its changes. Snapshot is called only after a committed Step.
type Execution interface {
	Step(ctx context.Context, turn Turn) (Transition, error)
	Snapshot() (ExecutionState, error)
}

// Turn is the input of one Step. Its Signals satisfy the Descriptor's signal
// schema and everything else in it is committed, so a Step checks only that
// each message answers something it awaits.
type Turn struct {
	Process ProcessID
	Step    uint64
	// At is when the Step started, by the wall clock of the writer. It can be
	// earlier than that of the previous Turn.
	At    time.Time
	Inbox Inbox
	// RequestedTermination is what the process has been asked to end with. Only
	// a Program with a TerminationGrace receives it, and then in every later
	// Turn. The process may still declare Effects, start children, and yield.
	// Its children run until it cancels them. It ends with [Terminate], or with
	// [Complete] or [Fail] if it has an outcome of its own.
	RequestedTermination Termination
}

// EffectID returns the ID of the Effect at index in the Transition this Step
// returns.
func (t Turn) EffectID(index uint32) EffectID {
	return EffectID{Process: t.Process, Step: t.Step, Index: index}
}

// NextEffectID returns the ID of the Effect a Step appends to effects.
func (t Turn) NextEffectID(effects []Effect) EffectID {
	return t.EffectID(uint32(len(effects)))
}

func (t Turn) Valid() bool {
	return t.Process.Valid() && t.Step != 0 && !t.At.IsZero()
}
