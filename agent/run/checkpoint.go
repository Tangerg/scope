package run

import (
	"math"
	"slices"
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

func (r ReapedChild) valid(parent ProcessID) bool {
	if !r.Key.Valid() || r.SpawnLSN == 0 {
		return false
	}
	child, err := parent.Child(r.Key)
	if err != nil {
		return false
	}
	for index, unknown := range r.Unknown {
		id := unknown.Effect.Intent.ID
		if !unknown.Program.Valid() || !unknown.Effect.valid() || !unknown.Effect.unknown() || !child.Contains(id.Process) {
			return false
		}
		if index > 0 && r.Unknown[index-1].Effect.Intent.ID.Compare(id) >= 0 {
			return false
		}
	}
	return true
}

func (r ReapedChild) clone() ReapedChild {
	r.Unknown = slices.Clone(r.Unknown)
	return r
}

// UnknownEffect is an Effect a reaped process left Unknown, with the Program
// that process ran.
type UnknownEffect struct {
	Program ProgramRef        `json:"program"`
	Effect  PendingCheckpoint `json:"effect"`
}

func (r *ReapedChild) UnmarshalJSON(data []byte) error {
	type wire ReapedChild
	return jsonwire.DecodeInto(data, (*wire)(r))
}

type ProcessCheckpoint struct {
	Started Started `json:"started"`
	// SpawnLSN belongs to the child until reaping. The root has no parent spawn.
	SpawnLSN LSN            `json:"spawn_lsn,omitzero"`
	State    ExecutionState `json:"state,omitzero"`
	Inbox    Inbox          `json:"inbox" jsonwire:"required"`
	// PriorReceipts covers signals that have left the inbox, including
	// undelivered messages discarded by termination. IDs are disjoint.
	PriorReceipts  []SignalReceipt     `json:"prior_receipts" jsonwire:"required"`
	ReapedChildren []ReapedChild       `json:"reaped_children" jsonwire:"required"`
	Waits          []WaitCheckpoint    `json:"waits" jsonwire:"required"`
	Pending        []PendingCheckpoint `json:"pending" jsonwire:"required"`
	Progress       ProcessProgress     `json:"progress" jsonwire:"required"`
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
	if p.State.Valid() != (p.Terminal == nil) || !p.reapedChildrenValid() || !p.pendingValid() || !p.deliveryValid(retained) {
		return false
	}
	if p.Terminal != nil && (!p.Terminal.Valid() || p.Paused || p.Yielded || p.Inbox.Len() != 0) {
		return false
	}
	return p.ExitedAt == nil || p.Terminal != nil && !p.ExitedAt.IsZero()
}

func (p ProcessCheckpoint) waitingValid(queued map[SignalID]struct{}, answers map[WaitKey]bool, activeChildren uint64) bool {
	if len(p.Waits) != 0 && (p.Terminal != nil || p.Progress.CommittedSteps == 0) {
		return false
	}
	if len(p.PriorReceipts) != 0 && p.Terminal == nil && p.Progress.CommittedSteps == 0 {
		return false
	}
	for index, receipt := range p.PriorReceipts {
		if !receipt.ID.Valid() || !receipt.PayloadDigest.Valid() || index > 0 && p.PriorReceipts[index-1].ID.String() >= receipt.ID.String() {
			return false
		}
		if _, duplicate := queued[receipt.ID]; duplicate {
			return false
		}
		if receipt.Wait.Valid() {
			if _, duplicate := answers[receipt.Wait]; duplicate || p.Progress.CommittedSteps == 0 {
				return false
			}
			answers[receipt.Wait] = false
		}
	}
	offered := false
	for index, wait := range p.Waits {
		if !wait.Wait.Valid() || index > 0 && p.Waits[index-1].Wait.compare(wait.Wait) >= 0 {
			return false
		}
		if inInbox, answered := answers[wait.Wait.Key]; answered && (!inInbox || wait.Pending) {
			return false
		}
		offered = offered || wait.Pending
	}
	if p.Yielded {
		return hasWakeSource(len(p.Pending), activeChildren, offered)
	}
	// Only a Yield can offer a wait. Without a subsequent delivery the
	// process cannot both retain that offer and be runnable.
	return !offered || p.Inbox.Len() != 0
}

// prepared reports whether id names an Effect this process could have prepared:
// one of its own, from a committed Step, within its prepared Effect count.
func (p ProcessCheckpoint) prepared(id EffectID) bool {
	return id.Process == p.Started.Process && id.Step <= p.Progress.CommittedSteps && uint64(id.Index) < p.Progress.preparedEffects(len(p.Pending))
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
	return true
}

func (p ProcessCheckpoint) deliveryValid(retained uint64) bool {
	signals := make(map[SignalID]struct{}, p.Inbox.signalCount())
	answers := make(map[WaitKey]bool)
	effects := make(map[EffectID]struct{})
	children := make(map[ProcessID]struct{})
	for _, message := range p.Inbox.All {
		switch value := message.(type) {
		case Signal:
			if !claim(signals, value.ID()) {
				return false
			}
			if key := value.Wait(); key.Valid() {
				if answers[key] || !p.waitAdmits(value) {
					return false
				}
				answers[key] = true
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
	exits := uint64(len(children))
	if exits > retained || uint64(len(effects)) > p.Progress.CompletedEffects {
		return false
	}
	if !p.resourcesValid(retained, exits, uint64(len(signals))) {
		return false
	}
	return p.waitingValid(signals, answers, retained-exits)
}

// claim records key and reports whether it was not already present.
func claim[K comparable](seen map[K]struct{}, key K) bool {
	if _, duplicate := seen[key]; duplicate {
		return false
	}
	seen[key] = struct{}{}
	return true
}

func (p ProcessCheckpoint) waitAdmits(signal Signal) bool {
	index, found := slices.BinarySearchFunc(p.Waits, signal.Wait(), func(wait WaitCheckpoint, key WaitKey) int {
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

func (p ProcessCheckpoint) resourcesValid(retained, exits, queuedSignals uint64) bool {
	reaped := uint64(len(p.ReapedChildren))
	signals := uint64(len(p.PriorReceipts)) + queuedSignals
	completed := p.Progress.CompletedEffects
	// Each started child required a completed start. Even pending effects
	// and children still running have reserved a future message.
	if completed < retained+reaped || !resourceQuantitiesFit(math.MaxUint64, completed, uint64(len(p.Pending)), signals, retained, reaped) {
		return false
	}
	usage := p.Progress.usage(len(p.Pending), signals, exits+reaped)
	return (usage.CommittedSteps != 0 || usage.PreparedEffects == 0) && p.Started.Budget.covers(usage, allocation{}, 0)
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
	process.messages, process.progress = slices.Clip(p.Inbox.messages), p.Progress
	process.paused, process.yielded = p.Paused, p.Yielded
	process.receipts.restore(p.PriorReceipts, p.Inbox)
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
				binding.offeredAt = p.Progress.CommittedSteps
			}
			process.waits[wait.Wait.Key] = binding
		}
	}
	for _, pending := range p.Pending {
		process.prepare(pending.Intent, pending.Outcome, len(p.Pending))
	}
	if p.Terminal != nil {
		process.terminal = *p.Terminal
	}
	if p.ExitedAt != nil {
		process.finish(*p.ExitedAt)
	}
	return process
}

func (p ProcessCheckpoint) clone() ProcessCheckpoint {
	p.PriorReceipts = slices.Clone(p.PriorReceipts)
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
