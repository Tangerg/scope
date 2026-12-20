package run

import (
	"slices"
	"strings"
	"time"

	"github.com/Tangerg/scope/agent/internal/jsonwire"
)

// Checkpoint materializes every acknowledged record before it. Recovery starts
// from the newest one without reading its prefix, so it is the authority for
// that prefix rather than a cache to be checked against it; it can only be
// written by the fenced writer that folded the prefix. Only this record carries
// opaque ExecutionState.
type Checkpoint struct {
	Processes []ProcessCheckpoint `json:"processes"`
}

func (Checkpoint) recordKind() RecordKind { return RecordKindCheckpoint }

func (c Checkpoint) valid() bool {
	if len(c.Processes) == 0 || !c.Processes[0].Started.Process.IsRoot() {
		return false
	}
	// Children precede their parent in reverse canonical order. Count each
	// resident child from its own identity when checking the parent's usage.
	retained := make(map[ProcessID]uint64)
	for index, process := range slices.Backward(c.Processes) {
		id := process.Started.Process
		if !process.valid(retained[id]) || index > 0 && c.Processes[index-1].Started.Process.compare(id) >= 0 {
			return false
		}
		delete(retained, id)
		if parent, child := id.Parent(); child {
			retained[parent]++
		} else if index != 0 {
			return false
		}
	}
	return len(retained) == 0
}

func (c Checkpoint) root() ProcessID {
	if len(c.Processes) == 0 {
		return ProcessID{}
	}
	return c.Processes[0].Started.Process.Root()
}

// tree attaches a checkpoint's canonically ordered processes parent first.
func (c Checkpoint) tree(head LSN, epoch Epoch) (*treeState, error) {
	state := newTreeState(c.Processes[0].Started)
	state.head, state.epoch = head, epoch
	state.rootProcess = c.Processes[0].process()
	for _, captured := range c.Processes[1:] {
		id := captured.Started.Process
		parentID, _ := id.Parent()
		parent := state.lookup(parentID)
		key, _ := id.Key()
		if parent == nil || parent.adopted(key) || parent.terminal.Valid() && captured.Terminal == nil {
			return nil, ErrInvalidLog
		}
		parent.retain(key, captured.process())
	}
	if err := state.restoreAccounting(head); err != nil {
		return nil, err
	}
	return state, nil
}

func (c Checkpoint) clone() Checkpoint {
	c.Processes = slices.Clone(c.Processes)
	for index := range c.Processes {
		c.Processes[index] = c.Processes[index].clone()
	}
	return c
}

// ReapedChild retains the history position for answer retries, the grant still
// charged to its parent, the descendants still counted against the tree limit,
// and the Unknown Effects its subtree exited with, which no later record can
// resolve or reach.
type ReapedChild struct {
	Key         ChildKey        `json:"key"`
	SpawnLSN    LSN             `json:"spawn_lsn"`
	Budget      Budget          `json:"budget" jsonwire:"required"`
	Descendants uint64          `json:"descendants" jsonwire:"required"`
	Unknown     []UnknownEffect `json:"unknown,omitempty"`
}

func (c ReapedChild) valid(parent ProcessID) bool {
	if !c.Key.Valid() || c.SpawnLSN == 0 {
		return false
	}
	child, err := parent.Child(c.Key)
	if err != nil {
		return false
	}
	for index, unknown := range c.Unknown {
		id := unknown.Effect.Intent.ID
		if !unknown.Program.Valid() || !unknown.Effect.valid() || !unknown.Effect.unknown() || !child.Contains(id.Process) {
			return false
		}
		if index > 0 && c.Unknown[index-1].Effect.Intent.ID.Compare(id) >= 0 {
			return false
		}
	}
	return true
}

func (c ReapedChild) clone() ReapedChild {
	c.Unknown = slices.Clone(c.Unknown)
	return c
}

// UnknownEffect is an Effect a reaped process left Unknown, with the Program
// that process ran.
type UnknownEffect struct {
	Program ProgramRef        `json:"program"`
	Effect  PendingCheckpoint `json:"effect"`
}

func (c *ReapedChild) UnmarshalJSON(data []byte) error {
	type wire ReapedChild
	return jsonwire.DecodeInto(data, (*wire)(c))
}

type ProcessCheckpoint struct {
	Started Started `json:"started"`
	// SpawnLSN belongs to the child until reaping. The root has no parent spawn.
	SpawnLSN       LSN                 `json:"spawn_lsn,omitzero"`
	State          ExecutionState      `json:"state,omitzero"`
	Inbox          Inbox               `json:"inbox" jsonwire:"required"`
	Receipts       []SignalReceipt     `json:"receipts" jsonwire:"required"`
	ReapedChildren []ReapedChild       `json:"reaped_children" jsonwire:"required"`
	Waits          []WaitCheckpoint    `json:"waits" jsonwire:"required"`
	Pending        []PendingCheckpoint `json:"pending" jsonwire:"required"`
	Usage          Usage               `json:"usage" jsonwire:"required"`
	Paused         bool                `json:"paused" jsonwire:"required"`
	Yielded        bool                `json:"yielded" jsonwire:"required"`
	Terminal       *Termination        `json:"terminal,omitzero"`
	// ExitedAt is the only fact an Exit adds to its Terminal; the process and
	// termination it would repeat already have their owners above.
	ExitedAt *time.Time `json:"exited_at,omitzero"`
}

func (p *ProcessCheckpoint) UnmarshalJSON(data []byte) error {
	type wire ProcessCheckpoint
	return jsonwire.DecodeInto(data, (*wire)(p))
}

// A live process is exactly one that still owns ExecutionState; only a
// terminal process can have exited.
func (p ProcessCheckpoint) valid(retained uint64) bool {
	if !p.Started.validDeclaration() || (p.SpawnLSN == 0) != p.Started.Process.IsRoot() {
		return false
	}
	if p.State.Valid() != (p.Terminal == nil) || !p.reapedChildrenValid() || !p.pendingValid() || !p.inboxValid() || !p.resourcesValid(retained) {
		return false
	}
	if p.Terminal != nil && (!p.Terminal.Valid() || p.Paused || p.Yielded || p.Inbox.Len() != 0) {
		return false
	}
	return p.ExitedAt == nil || p.Terminal != nil && !p.ExitedAt.IsZero()
}

func (p ProcessCheckpoint) waitsAndReceiptsValid(inbox map[SignalID]struct{}) bool {
	if len(p.Waits) != 0 && (p.Terminal != nil || p.Usage.CommittedSteps == 0) {
		return false
	}
	answers := make(map[WaitKey]bool)
	for index, receipt := range p.Receipts {
		if !receipt.ID.Valid() || !receipt.PayloadDigest.Valid() || index > 0 && p.Receipts[index-1].ID.String() >= receipt.ID.String() {
			return false
		}
		if receipt.Wait.Valid() {
			if _, duplicate := answers[receipt.Wait]; duplicate || p.Usage.CommittedSteps == 0 {
				return false
			}
			_, queued := inbox[receipt.ID]
			answers[receipt.Wait] = queued
		}
	}
	for index, wait := range p.Waits {
		if !wait.Wait.Valid() || index > 0 && p.Waits[index-1].Wait.compare(wait.Wait) >= 0 {
			return false
		}
		if queued, answered := answers[wait.Wait.Key]; answered && (!queued || wait.Pending) {
			return false
		}
	}
	return true
}

// prepared reports whether id names an Effect this process could have prepared:
// one of its own, from a committed Step, within its prepared Effect count.
func (p ProcessCheckpoint) prepared(id EffectID) bool {
	return id.Process == p.Started.Process && id.Step <= p.Usage.CommittedSteps && uint64(id.Index) < p.Usage.PreparedEffects
}

func (p ProcessCheckpoint) pendingValid() bool {
	for index, pending := range p.Pending {
		id := pending.Intent.ID
		if !pending.valid() || !p.prepared(id) || p.Started.permits(pending.Intent.Effect.Policy()) != nil {
			return false
		}
		if index > 0 && p.Pending[index-1].Intent.ID.Compare(id) >= 0 {
			return false
		}
	}
	return uint64(len(p.Pending)) <= p.Usage.PreparedEffects
}

func (p ProcessCheckpoint) inboxValid() bool {
	signals := make(map[SignalID]struct{})
	effects := make(map[EffectID]struct{})
	children := make(map[ProcessID]struct{})
	for _, message := range p.Inbox.All {
		switch value := message.(type) {
		case Signal:
			if !p.signalAdmitted(value) || !claim(signals, value.ID()) {
				return false
			}
		case Completion:
			if !p.completionOwed(value) || !claim(effects, value.Effect) {
				return false
			}
		case Exit:
			if parent, child := value.Child.Parent(); !child || parent != p.Started.Process || !claim(children, value.Child) {
				return false
			}
		default:
			return false
		}
	}
	return p.waitsAndReceiptsValid(signals) && resourceQuantitiesFit(p.Usage.AcceptedMessages, uint64(len(p.Receipts)), uint64(len(effects)), uint64(len(children))) && resourceQuantitiesFit(p.Usage.PreparedEffects, uint64(len(p.Pending)), uint64(len(effects)))
}

// claim records key and reports whether it was not already present.
func claim[K comparable](seen map[K]struct{}, key K) bool {
	if _, duplicate := seen[key]; duplicate {
		return false
	}
	seen[key] = struct{}{}
	return true
}

// signalAdmitted requires an undelivered signal to match its receipt and,
// when it answers a wait, the wait's admission rule.
func (p ProcessCheckpoint) signalAdmitted(signal Signal) bool {
	index, found := slices.BinarySearchFunc(p.Receipts, signal.ID(), func(receipt SignalReceipt, id SignalID) int { return strings.Compare(receipt.ID.String(), id.String()) })
	if !found || p.Receipts[index].confirm(signal) != nil {
		return false
	}
	if !signal.Wait().Valid() {
		return true
	}
	index, found = slices.BinarySearchFunc(p.Waits, signal.Wait(), func(wait WaitCheckpoint, key WaitKey) int {
		return wait.Wait.compareKey(key)
	})
	return found && p.Waits[index].Wait.Admits(signal.Payload()) == nil
}

// completionOwed requires an undelivered completion to settle an Effect this
// process prepared and no longer holds as pending.
func (p ProcessCheckpoint) completionOwed(completion Completion) bool {
	if !p.prepared(completion.Effect) {
		return false
	}
	_, pending := slices.BinarySearchFunc(p.Pending, completion.Effect, func(pending PendingCheckpoint, id EffectID) int { return pending.Intent.ID.Compare(id) })
	return !pending
}

func (p ProcessCheckpoint) resourcesValid(retained uint64) bool {
	budget, usage := p.Started.Budget, p.Usage
	children := retained + uint64(len(p.ReapedChildren))
	return budget.covers(usage, allocation{}) && (usage.CommittedSteps != 0 || usage.PreparedEffects == 0) && usage.PreparedEffects >= children && usage.AcceptedMessages >= children
}

func (p ProcessCheckpoint) reapedChildrenValid() bool {
	for index, child := range p.ReapedChildren {
		if !child.valid(p.Started.Process) || index > 0 && p.ReapedChildren[index-1].Key.String() >= child.Key.String() {
			return false
		}
	}
	return true
}

func (p ProcessCheckpoint) process() *processState {
	process := newProcessState(p.Started)
	process.spawnLSN = p.SpawnLSN
	// Recovery branches can share an immutable prefix, but each new writer
	// must append to its own storage.
	process.messages, process.usage = slices.Clip(p.Inbox.messages), p.Usage
	process.paused, process.yielded = p.Paused, p.Yielded
	for _, receipt := range p.Receipts {
		process.receipts.index(receipt)
	}
	if len(p.ReapedChildren) > 0 {
		process.reaped = make(map[ChildKey]ReapedChild, len(p.ReapedChildren))
		for _, child := range p.ReapedChildren {
			process.reaped[child.Key] = child.clone()
		}
	}
	if len(p.Waits) != 0 {
		process.waits = make(map[WaitKey]waitBinding, len(p.Waits))
		for _, wait := range p.Waits {
			binding := waitBinding{wait: wait.Wait}
			if wait.Pending {
				binding.offeredAt = p.Usage.CommittedSteps
			}
			process.waits[wait.Wait.Key] = binding
		}
	}
	for _, pending := range p.Pending {
		process.pending[pending.Intent.ID] = effectState{effect: pending.Intent.Effect, unknown: pending.Outcome}
	}
	if p.Terminal != nil {
		process.terminal = *p.Terminal
	}
	if p.ExitedAt != nil {
		process.exitedAt = *p.ExitedAt
		close(process.done)
	}
	return process
}

func (p ProcessCheckpoint) clone() ProcessCheckpoint {
	p.Receipts = slices.Clone(p.Receipts)
	p.ReapedChildren = slices.Clone(p.ReapedChildren)
	for index := range p.ReapedChildren {
		p.ReapedChildren[index] = p.ReapedChildren[index].clone()
	}
	p.Waits = slices.Clone(p.Waits)
	p.Pending = slices.Clone(p.Pending)
	if p.Terminal != nil {
		p.Terminal = new(*p.Terminal)
	}
	if p.ExitedAt != nil {
		p.ExitedAt = new(*p.ExitedAt)
	}
	return p
}

// WaitCheckpoint keeps a contract across withdrawal and while its answer
// is queued. After consumption only the SignalReceipt closes the key.
type WaitCheckpoint struct {
	Wait    Wait `json:"wait"`
	Pending bool `json:"pending" jsonwire:"required"`
}

func (w *WaitCheckpoint) UnmarshalJSON(data []byte) error {
	type wire WaitCheckpoint
	return jsonwire.DecodeInto(data, (*wire)(w))
}

// A pending effect has no outcome before dispatch. A definite outcome
// removes it, leaving only unknown outcomes in the pending set.
type PendingCheckpoint struct {
	Intent  EffectIntent `json:"intent"`
	Outcome Settlement   `json:"outcome,omitzero"`
}

func (p PendingCheckpoint) unknown() bool { return p.Outcome.Status() == SettlementStatusUnknown }

func (p PendingCheckpoint) valid() bool {
	return p.Intent.valid() && (!p.Outcome.Valid() || p.unknown() && p.Intent.Effect.Target() == EffectTargetDispatcher)
}

func (p PendingCheckpoint) inspect(epoch Epoch, program ProgramRef) PendingEffect {
	return PendingEffect{
		Request: EffectRequest{id: p.Intent.ID, epoch: epoch, program: program, effect: p.Intent.Effect},
		Outcome: p.Outcome,
	}
}
