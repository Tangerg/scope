package run

import (
	"errors"
	"fmt"
	"math"

	"github.com/Tangerg/scope/agent/internal/jsonwire"
)

// ErrResourceLimitExceeded reports a Budget or TreeLimits without room for what
// a process asks.
var ErrResourceLimitExceeded = NewClassifiedError(FailureKindExecution, "runtime.resource.limit_exceeded", "run: resource limit exceeded")

// ErrCounterExhausted reports a counter that would overflow, whatever the
// quotas allow. A Program whose own counter would overflow returns it too.
var ErrCounterExhausted = NewClassifiedError(FailureKindExecution, "runtime.counter.exhausted", "run: counter exhausted")

const (
	defaultMaxPendingMessages uint64 = 10_000
	defaultMaxDepth           uint32 = 16
	defaultMaxActiveChildren  uint32 = 16
)

// ProcessProgress counts the committed Steps of a process and its Effects with
// a definite outcome.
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

func (p ProcessProgress) usage(pending int, signals, activeChildren uint64) Usage {
	return Usage{
		CommittedSteps:   p.CommittedSteps,
		PreparedEffects:  p.preparedEffects(pending),
		AcceptedMessages: p.CompletedEffects - activeChildren + signals,
	}
}

// Usage counts what a process has used. Its JSON encoding requires every
// counter.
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

func (u Usage) AddRecord(record Record) (Usage, error) {
	_, increment := UsageFromRecord(record)
	return u.add(increment)
}

// UsageFromRecord returns the usage of record and the process charged for it.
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

// Budget bounds the work of a process and its descendants. A zero Quota is
// unlimited. What a process with a finite Quota grants a child is charged to it
// for good, used or not, and it cannot grant an unlimited one.
type Budget struct {
	Steps    Quota `json:"steps" jsonwire:"required"`
	Effects  Quota `json:"effects" jsonwire:"required"`
	Messages Quota `json:"messages" jsonwire:"required"`
}

func (b *Budget) UnmarshalJSON(data []byte) error {
	type wire Budget
	return jsonwire.DecodeInto(data, (*wire)(b))
}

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

// TreeLimits bounds a tree. A zero Quota is unlimited, and any other zero
// selects the value of [DefaultTreeLimits].
//
// MaxPendingMessages bounds the answers a process holds or awaits, including
// those of its pending Effects, and separately its queued Signals that name no
// Wait. A Step larger than MaxRecordBytes fails its process, and an outcome
// larger than that settles Unknown. A Checkpoint larger than MaxCheckpointBytes
// stops the writer.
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

// DefaultTreeLimits returns the limits a zero TreeLimits selects.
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

func (t TreeLimits) admitsChildren(children, active uint64) bool {
	return t.MaxChildren.Allows(children) && active <= uint64(t.MaxActiveChildren)
}

func (t TreeLimits) admitsTreeSize(processes uint64) bool {
	return t.MaxTreeProcesses.Allows(processes)
}

func (t TreeLimits) freeze(record Record) (frozenRecord, error) {
	kind, body, err := EncodeRecord(record)
	if err != nil {
		return frozenRecord{}, err
	}
	size := uint64(len(body))
	if !t.MaxRecordBytes.Allows(size) || kind == RecordKindCheckpoint && !t.MaxCheckpointBytes.Allows(size) {
		return frozenRecord{}, ErrResourceLimitExceeded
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
