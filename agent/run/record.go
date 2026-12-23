package run

import (
	"crypto/rand"
	"encoding/json/jsontext"
	jsonv2 "encoding/json/v2"
	"fmt"
	"iter"
	"time"

	"github.com/Tangerg/scope/agent/internal/enum"
	"github.com/Tangerg/scope/agent/internal/jsonwire"
)

func recordedNow() time.Time { return recordedTime(time.Now()) }

func recordedTime(at time.Time) time.Time { return at.UTC().Round(0) }

// RecordKind is the storage discriminator of a Record; a Store persists it
// beside the encoded body so DecodeRecord can restore the exact variant.
type RecordKind string

const (
	RecordKindStarted          RecordKind = "started"
	RecordKindSpawned          RecordKind = "spawned"
	RecordKindChildCanceled    RecordKind = "child_canceled"
	RecordKindActivated        RecordKind = "activated"
	RecordKindSignalAdmitted   RecordKind = "signal_admitted"
	RecordKindStepped          RecordKind = "stepped"
	RecordKindEffectSettled    RecordKind = "effect_settled"
	RecordKindExited           RecordKind = "exited"
	RecordKindCheckpoint       RecordKind = "checkpoint"
	RecordKindControlRequested RecordKind = "control_requested"
	RecordKindExecutionFailed  RecordKind = "execution_failed"
)

// Record is the closed set of facts a tree's log holds. Only this package
// implements it, so a Store can rely on EncodeRecord and DecodeRecord alone.
type Record interface {
	recordKind() RecordKind
	process() ProcessID
	valid() bool
}

// Started declares the root of a log. A checkpoint also retains this
// materialized declaration for each child it must resume.
type Started struct {
	Process      ProcessID     `json:"process"`
	Program      ProgramRef    `json:"program"`
	Input        Payload       `json:"input"`
	Budget       Budget        `json:"budget" jsonwire:"required"`
	Capabilities CapabilitySet `json:"capabilities" jsonwire:"required"`
	Limits       TreeLimits    `json:"limits,omitzero"`
	Deadline     time.Time     `json:"deadline,omitzero"`
	At           time.Time     `json:"at"`
}

func (s *Started) UnmarshalJSON(data []byte) error {
	type wire Started
	return jsonwire.DecodeInto(data, (*wire)(s))
}

func (Started) recordKind() RecordKind { return RecordKindStarted }
func (s Started) process() ProcessID   { return s.Process }

func (s Started) valid() bool { return s.Process.IsRoot() && s.validDeclaration() }

func (s Started) validDeclaration() bool {
	if !s.Program.Valid() || !s.Input.Valid() || s.At.IsZero() {
		return false
	}
	if s.Process.IsRoot() {
		return s.Limits.Valid()
	}
	return s.Process.Valid() && s.Limits == (TreeLimits{}) && (s.Deadline.IsZero() || s.Deadline.After(s.At))
}

// IntentDigest is derived from the accepted declaration. Persisting a separately
// writable digest would let a stale cache accept a conflicting idempotent Start.
func (s Started) IntentDigest() (Digest, error) {
	if err := validateRecord(s); err != nil {
		return Digest{}, err
	}
	return digestJSON(startIntent{Program: s.Program, Input: s.Input, Budget: s.Budget, Limits: s.Limits, Capabilities: s.Capabilities, Deadline: s.Deadline})
}

type startIntent struct {
	Program      ProgramRef
	Input        Payload
	Budget       Budget
	Limits       TreeLimits
	Capabilities CapabilitySet
	Deadline     time.Time
}

// Spawned starts a child and settles its parent's start Effect. The path
// identifies the parent and child key. Position selects the exact declaration
// that owns the input and grant. The Program identifies the child to observers
// reading from this position. The parent receives the child's Exit, not a
// message for this record.
type Spawned struct {
	Process  ProcessID      `json:"process"`
	Program  ProgramRef     `json:"program"`
	Position EffectPosition `json:"position"`
	At       time.Time      `json:"at"`
}

func (Spawned) recordKind() RecordKind { return RecordKindSpawned }
func (s Spawned) process() ProcessID   { return s.Process }
func (s Spawned) valid() bool          { return s.EffectID().Valid() && s.Program.Valid() && !s.At.IsZero() }

// EffectID names the parent's Effect that started the child.
func (s Spawned) EffectID() EffectID { return s.Process.parentEffect(s.Position) }

// ChildCanceled acknowledges the parent's cancellation of a direct child.
// The named Effect supplies the reason. An already exited child keeps its
// outcome, but still acknowledges the request.
type ChildCanceled struct {
	Process  ProcessID      `json:"process"`
	Position EffectPosition `json:"position"`
	At       time.Time      `json:"at"`
}

func (ChildCanceled) recordKind() RecordKind { return RecordKindChildCanceled }
func (c ChildCanceled) process() ProcessID   { return c.Process }
func (c ChildCanceled) valid() bool          { return c.EffectID().Valid() && !c.At.IsZero() }

// EffectID names the parent's Effect that canceled the child.
func (c ChildCanceled) EffectID() EffectID { return c.Process.parentEffect(c.Position) }

// EffectSettled projects the success delivered to the parent's inbox.
func (c ChildCanceled) EffectSettled() EffectSettled {
	return EffectSettled{ID: c.EffectID(), Outcome: appliedSettlement(), At: c.At}
}

// Activated advances the log to the next Epoch and names the writer that holds
// it. The resulting epoch is an entry coordinate, never a second input supplied
// by the writer. Every activation carries its own Writer, so a Store can tell a
// writer that retries its activation from another that races it.
type Activated struct {
	Writer string `json:"writer"`
}

func newActivation() Activated { return Activated{Writer: rand.Text()} }

func (Activated) recordKind() RecordKind { return RecordKindActivated }
func (Activated) process() ProcessID     { return ProcessID{} }
func (a Activated) valid() bool          { return validIdentity(a.Writer) }

type SignalAdmitted struct {
	Process ProcessID `json:"process"`
	Signal  Signal    `json:"signal"`
	At      time.Time `json:"at"`
}

func (SignalAdmitted) recordKind() RecordKind { return RecordKindSignalAdmitted }
func (s SignalAdmitted) process() ProcessID   { return s.Process }
func (s SignalAdmitted) valid() bool          { return s.Process.Valid() && s.Signal.Valid() && !s.At.IsZero() }

// Stepped commits one Step. Its Transition is the only encoding of the
// Effects the Step declared: committing it is the intent to perform them, and
// it is appended before any of them is dispatched. The other fields recreate the
// Turn it was given: Messages and Signals count what its Inbox held, and
// Terminating reports whether it carried the Termination the process had been
// asked for.
type Stepped struct {
	Process     ProcessID  `json:"process"`
	Step        uint64     `json:"step"`
	At          time.Time  `json:"at"`
	Messages    int        `json:"messages" jsonwire:"required"`
	Signals     int        `json:"signals,omitzero"`
	Terminating bool       `json:"terminating,omitzero"`
	Transition  Transition `json:"transition"`
}

func (Stepped) recordKind() RecordKind { return RecordKindStepped }
func (s Stepped) process() ProcessID   { return s.Process }

func (s Stepped) valid() bool {
	return s.Process.Valid() && s.Step > 0 && s.Transition.Valid() && s.Messages >= 0 && s.Signals >= 0 && !s.At.IsZero()
}

func (s Stepped) conform(program Descriptor) (Stepped, error) {
	if !s.Transition.Valid() {
		return Stepped{}, fmt.Errorf("%w: the Step returned none", ErrInvalidTransition)
	}
	if !s.Transition.output.Valid() {
		return s, nil
	}
	output, err := program.AdmitOutput(s.Transition.output)
	if err != nil {
		return Stepped{}, err
	}
	s.Transition.output = output
	return s, nil
}

// Intents yields declared Effects in order under their committed identities.
func (s Stepped) Intents() iter.Seq[EffectIntent] {
	return func(yield func(EffectIntent) bool) {
		turn := Turn{Process: s.Process, Step: s.Step}
		for i, effect := range s.Transition.effects {
			if !yield(EffectIntent{ID: turn.EffectID(uint32(i)), Effect: effect}) {
				return
			}
		}
	}
}

// EffectIntent is an Effect a committed Step declared, under its identity. It
// is derived from Stepped and is never a log record of its own.
type EffectIntent struct {
	ID     EffectID `json:"id"`
	Effect Effect   `json:"effect"`
}

type EffectSettled struct {
	ID      EffectID   `json:"id"`
	Outcome Settlement `json:"outcome"`
	At      time.Time  `json:"at"`
}

func (EffectSettled) recordKind() RecordKind { return RecordKindEffectSettled }
func (e EffectSettled) process() ProcessID   { return e.ID.Process }

func (e EffectSettled) valid() bool {
	return e.ID.Valid() && !e.At.IsZero() && e.Outcome.Valid()
}

type Exited struct {
	Process     ProcessID   `json:"process"`
	Termination Termination `json:"termination"`
	At          time.Time   `json:"at"`
}

func (Exited) recordKind() RecordKind { return RecordKindExited }
func (e Exited) process() ProcessID   { return e.Process }

func (e Exited) valid() bool {
	return e.Process.Valid() && e.Termination.Valid() && !e.At.IsZero()
}

type ExecutionFailed struct {
	Process ProcessID `json:"process"`
	Failure Failure   `json:"failure"`
	At      time.Time `json:"at"`
}

func (ExecutionFailed) recordKind() RecordKind { return RecordKindExecutionFailed }
func (e ExecutionFailed) process() ProcessID   { return e.Process }

func (e ExecutionFailed) valid() bool {
	return e.Process.Valid() && e.Failure.Valid() && !e.At.IsZero()
}

// ControlKind names the command a Host gave a process. The Runtime gives two
// itself: a deadline when the Deadline or Timeout a process was started with or
// the context of [Runtime.Run] expires, and an expiry when a process outlives
// its TerminationGrace.
type ControlKind string

const (
	ControlKindPause    ControlKind = "pause"
	ControlKindResume   ControlKind = "resume"
	ControlKindCancel   ControlKind = "cancel"
	ControlKindKill     ControlKind = "kill"
	ControlKindDeadline ControlKind = "deadline"
	ControlKindExpire   ControlKind = "expire"
)

func (c ControlKind) Valid() bool {
	switch c {
	case ControlKindPause, ControlKindResume, ControlKindCancel, ControlKindKill, ControlKindDeadline, ControlKindExpire:
		return true
	default:
		return false
	}
}

func (c ControlKind) String() string { return enum.String(c) }

func (c ControlKind) admits(reason, correlationID string) bool {
	if correlationID != "" && (c != ControlKindCancel || !validIdentity(correlationID)) {
		return false
	}
	if c == ControlKindResume || c == ControlKindExpire {
		return reason == ""
	}
	return c.Valid() && ValidTerminationReason(reason)
}

// ControlRequested records a Host command. Requests made by a parent
// originate in its Step and take effect through ChildCanceled.
type ControlRequested struct {
	Process       ProcessID   `json:"process"`
	Kind          ControlKind `json:"kind"`
	Reason        string      `json:"reason"`
	At            time.Time   `json:"at"`
	CorrelationID string      `json:"correlation_id,omitempty"`
}

func (ControlRequested) recordKind() RecordKind { return RecordKindControlRequested }
func (c ControlRequested) process() ProcessID   { return c.Process }

func (c ControlRequested) valid() bool {
	return c.Process.Valid() && !c.At.IsZero() && c.Kind.admits(c.Reason, c.CorrelationID)
}

func (c ControlRequested) termination() Termination {
	cause := TerminationCauseHostCancellation
	switch {
	case c.Kind == ControlKindKill:
		cause = TerminationCauseKill
	case c.Kind == ControlKindDeadline && c.Process.IsRoot():
		cause = TerminationCauseHostDeadline
	case c.Kind == ControlKindDeadline:
		cause = TerminationCauseParentDeadline
	}
	return Termination{cause: cause, reason: c.Reason, correlationID: c.CorrelationID}
}

type frozenRecord struct {
	record Record
	body   []byte
}

func knownRecord(record Record) bool {
	switch record.(type) {
	case Started, Spawned, ChildCanceled, Activated, SignalAdmitted, Stepped, EffectSettled,
		Exited, Checkpoint, ControlRequested, ExecutionFailed:
		return true
	default:
		return false
	}
}

func admitRecord(record Record) (Record, error) {
	if checkpoint, ok := record.(Checkpoint); ok {
		processes, err := checkpoint.admitProcesses()
		if err != nil {
			return nil, err
		}
		if processes != nil {
			checkpoint.Processes = processes
			return checkpoint, nil
		}
		return record, nil
	}
	if err := validateRecord(record); err != nil {
		return nil, err
	}
	return record, nil
}

func detachRecord(record Record) Record {
	if checkpoint, ok := record.(Checkpoint); ok {
		return checkpoint.clone()
	}
	return record
}

func validateRecord(record Record) error {
	if !knownRecord(record) || !record.valid() {
		return ErrInvalidLog
	}
	return nil
}

func EncodeRecord(record Record) (RecordKind, []byte, error) {
	if err := validateRecord(record); err != nil {
		return "", nil, err
	}
	return encodeAdmittedRecord(record)
}

func encodeAdmittedRecord(record Record) (RecordKind, []byte, error) {
	encoded, err := jsonv2.Marshal(record, jsonv2.Deterministic(true))
	if err != nil {
		return "", nil, fmt.Errorf("%w: %w", ErrInvalidLog, err)
	}
	return record.recordKind(), encoded, nil
}

func DecodeRecord(kind RecordKind, data []byte) (Record, error) {
	record, err := decodeRecord(kind, data)
	if err != nil {
		return nil, err
	}
	return admitRecord(record)
}

func decodeRecord(kind RecordKind, data []byte) (Record, error) {
	if jsontext.Value(data).Kind() != '{' {
		return nil, ErrInvalidLog
	}
	var value Record
	var err error
	switch kind {
	case RecordKindStarted:
		var start Started
		err = start.UnmarshalJSON(data)
		value = start
	case RecordKindChildCanceled:
		value, err = jsonwire.Decode[ChildCanceled](data)
	case RecordKindSpawned:
		value, err = jsonwire.Decode[Spawned](data)
	case RecordKindActivated:
		value, err = jsonwire.Decode[Activated](data)
	case RecordKindSignalAdmitted:
		value, err = jsonwire.Decode[SignalAdmitted](data)
	case RecordKindStepped:
		value, err = jsonwire.Decode[Stepped](data)
	case RecordKindEffectSettled:
		value, err = jsonwire.Decode[EffectSettled](data)
	case RecordKindExited:
		value, err = jsonwire.Decode[Exited](data)
	case RecordKindExecutionFailed:
		value, err = jsonwire.Decode[ExecutionFailed](data)
	case RecordKindCheckpoint:
		value, err = jsonwire.Decode[Checkpoint](data)
	case RecordKindControlRequested:
		value, err = jsonwire.Decode[ControlRequested](data)
	default:
		return nil, ErrInvalidLog
	}
	if err != nil {
		return nil, fmt.Errorf("%w: %w", ErrInvalidLog, err)
	}
	return value, nil
}
