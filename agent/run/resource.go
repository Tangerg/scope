package run

import (
	"errors"
	"fmt"
	"math"

	"github.com/Tangerg/scope/agent/internal/jsonwire"
)

// ErrResourceLimitExceeded reports a designed execution bound, not a Runtime defect.
var ErrResourceLimitExceeded = NewClassifiedError(failureRuntimeResourceLimitExceeded.Kind(), failureRuntimeResourceLimitExceeded.Code(), "run: resource limit exceeded")

// ErrCounterExhausted reports exhausted numeric identity or accounting space,
// independently of the Host's quota policy. Work stops before a counter wraps.
// Strategies exhausting their own counters report this same sentinel.
var ErrCounterExhausted = NewClassifiedError(failureRuntimeCounterExhausted.Kind(), failureRuntimeCounterExhausted.Code(), "run: counter exhausted")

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

func (p ProcessProgress) preparedEffects(pending int) uint64 {
	return p.CompletedEffects + uint64(pending)
}

// A definite completion counts even when termination discards the message.
// Signals and child exits are the only other sources of accepted messages.
func (p ProcessProgress) usage(pending int, signals, exits uint64) Usage {
	return Usage{
		CommittedSteps:   p.CommittedSteps,
		PreparedEffects:  p.preparedEffects(pending),
		AcceptedMessages: p.CompletedEffects + signals + exits,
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
	if !resourceQuantitiesFit(math.MaxUint64, u.CommittedSteps, other.CommittedSteps) ||
		!resourceQuantitiesFit(math.MaxUint64, u.PreparedEffects, other.PreparedEffects) ||
		!resourceQuantitiesFit(math.MaxUint64, u.AcceptedMessages, other.AcceptedMessages) {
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
	case Spawned:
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

func (b Budget) allocation(requested Budget) (allocation, bool) {
	steps, stepsOK := b.Steps.allocation(requested.Steps)
	effects, effectsOK := b.Effects.allocation(requested.Effects)
	messages, messagesOK := b.Messages.allocation(requested.Messages)
	return allocation{Steps: steps, Effects: effects, Messages: messages}, stepsOK && effectsOK && messagesOK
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

func (a allocation) add(other allocation) (allocation, bool) {
	if !resourceQuantitiesFit(math.MaxUint64, a.Steps, other.Steps) ||
		!resourceQuantitiesFit(math.MaxUint64, a.Effects, other.Effects) ||
		!resourceQuantitiesFit(math.MaxUint64, a.Messages, other.Messages) {
		return allocation{}, false
	}
	return allocation{Steps: a.Steps + other.Steps, Effects: a.Effects + other.Effects, Messages: a.Messages + other.Messages}, true
}

func resourceQuantitiesFit(limit uint64, quantities ...uint64) bool {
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
// limits. Message capacity reserves Completions and child Exits before dispatch,
// so admitted work can finish even while external Signals arrive.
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

// admitRecord bounds each encoded record, and checkpoints separately, because a
// record is the unit a Store must accept atomically. The enclosing Entry or
// Batch has already admitted its structure and membership.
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

func (t TreeLimits) admitRecordBytes(kind RecordKind, size uint64) error {
	if !t.MaxRecordBytes.Allows(size) || kind == RecordKindCheckpoint && !t.MaxCheckpointBytes.Allows(size) {
		return ErrResourceLimitExceeded
	}
	return nil
}
