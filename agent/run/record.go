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

// RecordKind names the type of a Record. A Store keeps it beside the encoded
// body for [DecodeRecord].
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

// Record is one fact in the log of a tree. Its types are those of this package,
// one for each RecordKind.
type Record interface {
	recordKind() RecordKind
	process() ProcessID
	valid() bool
}

// Started starts the root of a tree. In a Checkpoint it describes any process.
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

// IntentDigest is the digest of everything a [StartRequest] asks for. Two
// requests with one StartID agree if their digests do.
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

// Spawned starts a child. Process names the parent and the ChildKey, and
// Position the Effect of the parent that holds the input and the grants.
type Spawned struct {
	Process  ProcessID      `json:"process"`
	Program  ProgramRef     `json:"program"`
	Position EffectPosition `json:"position"`
	At       time.Time      `json:"at"`
}

func (Spawned) recordKind() RecordKind { return RecordKindSpawned }
func (s Spawned) process() ProcessID   { return s.Process }
func (s Spawned) valid() bool          { return s.EffectID().Valid() && s.Program.Valid() && !s.At.IsZero() }

// EffectID returns the Effect of the parent that started the child.
func (s Spawned) EffectID() EffectID { return s.Process.parentEffect(s.Position) }

// ChildCanceled settles the Effect with which a parent canceled a child. A
// child that had exited keeps its outcome.
type ChildCanceled struct {
	Process  ProcessID      `json:"process"`
	Position EffectPosition `json:"position"`
	At       time.Time      `json:"at"`
}

func (ChildCanceled) recordKind() RecordKind { return RecordKindChildCanceled }
func (c ChildCanceled) process() ProcessID   { return c.Process }
func (c ChildCanceled) valid() bool          { return c.EffectID().Valid() && !c.At.IsZero() }

// EffectID returns the Effect of the parent that canceled the child.
func (c ChildCanceled) EffectID() EffectID { return c.Process.parentEffect(c.Position) }

// EffectSettled returns the settlement the parent receives.
func (c ChildCanceled) EffectSettled() EffectSettled {
	return EffectSettled{ID: c.EffectID(), Outcome: appliedSettlement(), At: c.At}
}

// Activated starts the next Epoch. Every activation has a Writer of its own, so
// a Store can tell its retry from the activation of another writer.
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

// Stepped commits the Transition of one Step, before any Effect it declares is
// dispatched. The other fields restore the Turn: Messages and Signals count
// what its Inbox held, and Terminating reports whether it had a
// RequestedTermination.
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

// Intents yields the Effects the Step declared, in order.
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

// EffectIntent is an Effect with its ID.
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

// ControlKind is a command a Host gives a process. Two come from the Runtime: a
// deadline when the Deadline or Timeout of a process or the context of
// [Runtime.Run] expires, and an expiry when a process outlives its
// TerminationGrace.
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

// ControlRequested gives a process a command. A parent cancels its child with a
// [ChildCanceled] instead.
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
	if err == nil {
		err = validateRecord(record)
	}
	if err != nil {
		return nil, err
	}
	return record, nil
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
