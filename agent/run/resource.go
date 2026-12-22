package run

import (
	"errors"
	"fmt"
	"math"

	"github.com/Tangerg/scope/agent/internal/jsonwire"
)

// ErrResourceLimitExceeded reports a designed execution bound, not a Runtime defect.
var ErrResourceLimitExceeded = NewClassifiedError(FailureKindExecution, "runtime.resource.limit_exceeded", "run: resource limit exceeded")

// ErrCounterExhausted reports exhausted numeric identity or accounting space,
// independently of the Host's quota policy. Work stops before a counter wraps.
// Strategies exhausting their own counters report this same sentinel.
var ErrCounterExhausted = NewClassifiedError(FailureKindExecution, "runtime.counter.exhausted", "run: counter exhausted")

const (
	defaultMaxPendingMessages uint64 = 10_000
	defaultMaxDepth           uint32 = 16
	defaultMaxActiveChildren  uint32 = 16
)

// ProcessProgress keeps the two cumulative counts that outlive their
// source records. An unknown settlement remains pending until resolved.
type ProcessProgress struct {
	CommittedSteps   uint64 `json:"committed_steps" jsonwire:"required"`
	CompletedEffects uint64 `json:"completed_effects" jsonwire:"required"`
}

func (p *ProcessProgress) UnmarshalJSON(data []byte) error {
	type wire ProcessProgress
	return jsonwire.DecodeInto(data, (*wire)(p))
}

func (p ProcessProgress) restorable(terminal Termination) bool {
	return !terminal.Valid() && p.CommittedSteps != 0
}

func (p ProcessProgress) preparedEffects(pending int) uint64 {
	return p.CompletedEffects + uint64(pending)
}

// Each completed Effect owes one message, counted even when termination
// discards it. A start answers with its child's Exit, so a child still active
// has not delivered the message its completed start owes.
func (p ProcessProgress) usage(pending int, signals, activeChildren uint64) Usage {
	return Usage{
		CommittedSteps:   p.CommittedSteps,
		PreparedEffects:  p.preparedEffects(pending),
		AcceptedMessages: p.CompletedEffects - activeChildren + signals,
	}
}

// Counters are projections of committed records; transient delta delivery cannot
// change durable usage. Each decoded counter must be present, including zero.
type Usage struct {
	CommittedSteps   uint64 `json:"committed_steps" jsonwire:"required"`
	PreparedEffects  uint64 `json:"prepared_effects" jsonwire:"required"`
	AcceptedMessages uint64 `json:"accepted_messages" jsonwire:"required"`
}

func (u *Usage) UnmarshalJSON(data []byte) error {
	type wire Usage
	return jsonwire.DecodeInto(data, (*wire)(u))
}

func (u Usage) add(other Usage) (Usage, error) {
	if !sumFits(math.MaxUint64, u.CommittedSteps, other.CommittedSteps) ||
		!sumFits(math.MaxUint64, u.PreparedEffects, other.PreparedEffects) ||
		!sumFits(math.MaxUint64, u.AcceptedMessages, other.AcceptedMessages) {
		return Usage{}, ErrCounterExhausted
	}
	return Usage{
		CommittedSteps:   u.CommittedSteps + other.CommittedSteps,
		PreparedEffects:  u.PreparedEffects + other.PreparedEffects,
		AcceptedMessages: u.AcceptedMessages + other.AcceptedMessages,
	}, nil
}

// AddRecord counts one committed record toward a historical total.
func (u Usage) AddRecord(record Record) (Usage, error) {
	_, increment := UsageFromRecord(record)
	return u.add(increment)
}

// UsageFromRecord projects the contribution owned by one committed record.
// History and observers retain charges for processes already reaped. A
// live process can derive its own totals directly from the current state.
func UsageFromRecord(record Record) (ProcessID, Usage) {
	switch value := record.(type) {
	case Stepped:
		return value.Process, Usage{CommittedSteps: 1, PreparedEffects: uint64(len(value.Transition.effects))}
	case SignalAdmitted:
		return value.Process, Usage{AcceptedMessages: 1}
	case ChildCanceled:
		return value.EffectID().Process, Usage{AcceptedMessages: 1}
	case EffectSettled:
		if value.Outcome.Status() != SettlementStatusUnknown {
			return value.ID.Process, Usage{AcceptedMessages: 1}
		}
	case Exited:
		if parent, child := value.Process.Parent(); child {
			return parent, Usage{AcceptedMessages: 1}
		}
	}
	return ProcessID{}, Usage{}
}

// Budget grants cumulative work authority. Zero quotas are unlimited. A finite
// parent permanently charges child grants, including unused child work. An
// unlimited parent grants either kind without a finite debit. Each dimension
// is independent; a finite parent cannot grant an unlimited child quota.
type Budget struct {
	Steps    Quota `json:"steps" jsonwire:"required"`
	Effects  Quota `json:"effects" jsonwire:"required"`
	Messages Quota `json:"messages" jsonwire:"required"`
}

func (b *Budget) UnmarshalJSON(data []byte) error {
	type wire Budget
	return jsonwire.DecodeInto(data, (*wire)(b))
}

// allocate projects the cumulative grants. Unlimited dimensions never
// accrue a debit, even for a finite child.
func (b Budget) allocate(granted allocation, child Budget) (allocation, bool) {
	steps, stepsOK := b.Steps.allocate(granted.Steps, child.Steps)
	effects, effectsOK := b.Effects.allocate(granted.Effects, child.Effects)
	messages, messagesOK := b.Messages.allocate(granted.Messages, child.Messages)
	if !stepsOK || !effectsOK || !messagesOK {
		return allocation{}, false
	}
	return allocation{Steps: steps, Effects: effects, Messages: messages}, true
}

func (b Budget) covers(usage Usage, granted allocation, reservedMessages uint64) bool {
	return b.Steps.Allows(usage.CommittedSteps, granted.Steps) &&
		b.Effects.Allows(usage.PreparedEffects, granted.Effects) &&
		b.Messages.Allows(usage.AcceptedMessages, granted.Messages, reservedMessages)
}

// allocation is the permanent debit against a parent's finite dimensions.
type allocation struct {
	Steps    uint64
	Effects  uint64
	Messages uint64
}

func sumFits(limit uint64, quantities ...uint64) bool {
	remaining := limit
	for _, quantity := range quantities {
		if quantity > remaining {
			return false
		}
		remaining -= quantity
	}
	return true
}

// Root Started owns the resolved policy. Child records never repeat these
// limits. Message capacity reserves the answer to every Effect before dispatch,
// so admitted work can finish even while external Signals arrive.
// A Step over MaxRecordBytes fails its process, and an outcome over it settles
// Unknown. A checkpoint covers the whole tree, so one over its limit stops the
// writer.
type TreeLimits struct {
	MaxRecordBytes     Quota  `json:"max_record_bytes" jsonwire:"required"`
	MaxCheckpointBytes Quota  `json:"max_checkpoint_bytes" jsonwire:"required"`
	MaxPendingMessages uint64 `json:"max_pending_messages" jsonwire:"required"`
	MaxDepth           uint32 `json:"max_depth" jsonwire:"required"`
	MaxChildren        Quota  `json:"max_children" jsonwire:"required"`
	MaxActiveChildren  uint32 `json:"max_active_children" jsonwire:"required"`
	MaxTreeProcesses   Quota  `json:"max_tree_processes" jsonwire:"required"`
}

func (t *TreeLimits) UnmarshalJSON(data []byte) error {
	type wire TreeLimits
	return jsonwire.DecodeInto(data, (*wire)(t))
}

// DefaultTreeLimits returns conservative structured-concurrency and mailbox
// bounds; cumulative counts and record bytes remain unlimited.
func DefaultTreeLimits() TreeLimits {
	return TreeLimits{
		MaxPendingMessages: defaultMaxPendingMessages,
		MaxDepth:           defaultMaxDepth,
		MaxActiveChildren:  defaultMaxActiveChildren,
	}
}

func (t TreeLimits) Valid() bool {
	return t.validate() == nil
}

func (t TreeLimits) resolve() (TreeLimits, error) {
	effective := t
	defaults := DefaultTreeLimits()
	if effective.MaxPendingMessages == 0 {
		effective.MaxPendingMessages = defaults.MaxPendingMessages
	}
	if effective.MaxDepth == 0 {
		effective.MaxDepth = defaults.MaxDepth
	}
	if effective.MaxActiveChildren == 0 {
		effective.MaxActiveChildren = defaults.MaxActiveChildren
	}
	if err := effective.validate(); err != nil {
		return TreeLimits{}, fmt.Errorf("%w: tree limits: %w", ErrInvalidConfig, err)
	}
	return effective, nil
}

func (t TreeLimits) validate() error {
	switch {
	case !t.MaxTreeProcesses.Allows(1):
		return errors.New("MaxTreeProcesses must admit the root Process")
	case t.MaxPendingMessages == 0:
		return errors.New("MaxPendingMessages must be greater than zero")
	case t.MaxPendingMessages > math.MaxUint32:
		return errors.New("MaxPendingMessages exceeds the representable Transition capacity")
	case t.MaxDepth == 0:
		return errors.New("MaxDepth must be greater than zero")
	case t.MaxActiveChildren == 0:
		return errors.New("MaxActiveChildren must be greater than zero")
	default:
		return nil
	}
}

func (t TreeLimits) admitsDepth(depth uint32) bool { return depth <= t.MaxDepth }

func (t TreeLimits) admitsChildren(children, active uint64) bool {
	return t.MaxChildren.Allows(children) && active <= uint64(t.MaxActiveChildren)
}

func (t TreeLimits) admitsTreeSize(processes uint64) bool {
	return t.MaxTreeProcesses.Allows(processes)
}

// freeze admits record's structure and encoded size and fixes both. Whoever
// proposes a record freezes it, and so learns there whether the log can hold it.
func (t TreeLimits) freeze(record Record) (frozenRecord, error) {
	record, err := admitRecord(record)
	if err != nil {
		return frozenRecord{}, err
	}
	kind, body, err := encodeAdmittedRecord(record)
	if err != nil {
		return frozenRecord{}, err
	}
	if err := t.admitRecordBytes(kind, uint64(len(body))); err != nil {
		return frozenRecord{}, err
	}
	return frozenRecord{record: detachRecord(record), body: body}, nil
}

func (t TreeLimits) freezeAll(records []Record) ([]frozenRecord, error) {
	frozen := make([]frozenRecord, len(records))
	for i, record := range records {
		var err error
		if frozen[i], err = t.freeze(record); err != nil {
			return nil, err
		}
	}
	return frozen, nil
}

// admitRecord holds a record read from a log, whose Entry already admitted its
// structure, to the size its writer had to respect.
func (t TreeLimits) admitRecord(record Record) error {
	kind := record.recordKind()
	if bounded := t.MaxRecordBytes.limited || kind == RecordKindCheckpoint && t.MaxCheckpointBytes.limited; !bounded {
		return nil
	}
	_, encoded, err := encodeAdmittedRecord(record)
	if err != nil {
		return err
	}
	return t.admitRecordBytes(kind, uint64(len(encoded)))
}

// admitRecordBytes bounds each encoded record, and checkpoints separately,
// because a record is the unit a Store must accept atomically.
func (t TreeLimits) admitRecordBytes(kind RecordKind, size uint64) error {
	if !t.MaxRecordBytes.Allows(size) || kind == RecordKindCheckpoint && !t.MaxCheckpointBytes.Allows(size) {
		return ErrResourceLimitExceeded
	}
	return nil
}
