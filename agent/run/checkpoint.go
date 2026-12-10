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
	if len(c.Processes) == 0 || c.Processes[0].Started.Process.Depth() != 0 {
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
func (c Checkpoint) tree(root ProcessID, entry Entry) (*treeState, error) {
	if len(c.Processes) == 0 || c.Processes[0].Started.Process != root {
		return nil, ErrInvalidLog
	}
	state := newTreeState(root)
	state.head, state.epoch = entry.LSN, entry.Epoch
	state.rootProcess = c.Processes[0].process()
	state.limits = state.rootProcess.started.Limits
	for _, captured := range c.Processes[1:] {
		id := captured.Started.Process
		parentID, _ := id.Parent()
		parent := state.lookup(parentID)
		key, _ := id.Key()
		if parent == nil || parent.adopted(key) {
			return nil, ErrInvalidLog
		}
		parent.retain(key, captured.process())
	}
	if err := state.restoreAccounting(entry.LSN); err != nil {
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
	for index := range c.Unknown {
		c.Unknown[index].Effect = c.Unknown[index].Effect.clone()
	}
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
	if !p.Started.valid() || (p.SpawnLSN == 0) != (p.Started.Process.Depth() == 0) {
		return false
	}
	if p.State.Valid() != (p.Terminal == nil) || !p.reapedChildrenValid() || !p.waitsAndReceiptsValid() || !p.pendingValid() || !p.inboxValid() || !p.resourcesValid(retained) {
		return false
	}
	if p.Terminal != nil && (!p.Terminal.Valid() || p.Paused || p.Yielded) {
		return false
	}
	return p.ExitedAt == nil || p.Terminal != nil && !p.ExitedAt.IsZero()
}

func (p ProcessCheckpoint) waitsAndReceiptsValid() bool {
	waits := make(map[WaitKey]WaitCheckpoint, len(p.Waits))
	for index, wait := range p.Waits {
		if !wait.Wait.Valid() || index > 0 && p.Waits[index-1].Wait.Key.String() >= wait.Wait.Key.String() || p.Terminal != nil && wait.Pending {
			return false
		}
		waits[wait.Wait.Key] = wait
	}
	answered := make(map[WaitKey]struct{})
	for index, receipt := range p.Receipts {
		if !receipt.ID.Valid() || !receipt.Digest.Valid() || index > 0 && p.Receipts[index-1].ID.String() >= receipt.ID.String() {
			return false
		}
		if receipt.Wait.Valid() {
			wait, exists := waits[receipt.Wait]
			if !exists || wait.Pending || !claim(answered, receipt.Wait) {
				return false
			}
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
	for _, message := range p.Inbox {
		switch value := message.(type) {
		case Signal:
			if !p.signalAdmitted(value) || !claim(signals, value.ID) {
				return false
			}
		case Completion:
			if !p.completionOwed(value) || !claim(effects, value.Effect) {
				return false
			}
		case Exit:
			if parent, child := value.Child.Parent(); !value.Valid() || !child || parent != p.Started.Process || !claim(children, value.Child) {
				return false
			}
		default:
			return false
		}
	}
	return resourceQuantitiesFit(p.Usage.AcceptedMessages, uint64(len(p.Receipts)), uint64(len(effects)), uint64(len(children))) && resourceQuantitiesFit(p.Usage.PreparedEffects, uint64(len(p.Pending)), uint64(len(effects)))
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
	index, found := slices.BinarySearchFunc(p.Receipts, signal.ID, func(receipt SignalReceipt, id SignalID) int { return strings.Compare(receipt.ID.String(), id.String()) })
	if !signal.Valid() || !found || p.Receipts[index] != signal.receipt() {
		return false
	}
	if !signal.Wait.Valid() {
		return true
	}
	index, found = slices.BinarySearchFunc(p.Waits, signal.Wait, func(wait WaitCheckpoint, key WaitKey) int {
		return strings.Compare(wait.Wait.Key.String(), key.String())
	})
	return found && p.Waits[index].Wait.Admits(signal.Payload) == nil
}

// completionOwed requires an undelivered completion to settle an Effect this
// process prepared and no longer holds as pending.
func (p ProcessCheckpoint) completionOwed(completion Completion) bool {
	if !completion.Valid() || !p.prepared(completion.Effect) {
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
	process.inbox, process.usage = slices.Clone(p.Inbox), p.Usage
	process.paused, process.yielded = p.Paused, p.Yielded
	for _, receipt := range p.Receipts {
		process.receipts.add(receipt)
	}
	if len(p.ReapedChildren) > 0 {
		process.reaped = make(map[ChildKey]ReapedChild, len(p.ReapedChildren))
		for _, child := range p.ReapedChildren {
			process.reaped[child.Key] = child.clone()
		}
	}
	for _, wait := range p.Waits {
		process.waits[wait.Wait.Key] = wait.Wait
		if wait.Pending {
			process.offered[wait.Wait.Key] = true
		}
	}
	for _, pending := range p.Pending {
		process.pending[pending.Intent.ID] = pending.clone()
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
	p.Inbox = slices.Clone(p.Inbox)
	p.Receipts = slices.Clone(p.Receipts)
	p.ReapedChildren = slices.Clone(p.ReapedChildren)
	for index := range p.ReapedChildren {
		p.ReapedChildren[index] = p.ReapedChildren[index].clone()
	}
	p.Waits = slices.Clone(p.Waits)
	p.Pending = slices.Clone(p.Pending)
	for index := range p.Pending {
		p.Pending[index] = p.Pending[index].clone()
	}
	if p.Terminal != nil {
		p.Terminal = new(*p.Terminal)
	}
	if p.ExitedAt != nil {
		p.ExitedAt = new(*p.ExitedAt)
	}
	return p
}

// Retaining the first contract after withdrawal keeps a WaitKey immutable even
// when recovery starts after its original declaration.
type WaitCheckpoint struct {
	Wait    Wait `json:"wait"`
	Pending bool `json:"pending" jsonwire:"required"`
}

func (w *WaitCheckpoint) UnmarshalJSON(data []byte) error {
	type wire WaitCheckpoint
	return jsonwire.DecodeInto(data, (*wire)(w))
}

type PendingCheckpoint struct {
	Intent  EffectIntent `json:"intent"`
	Outcome *Settlement  `json:"outcome,omitzero"`
	Failure *Failure     `json:"failure,omitzero"`
}

// A definite settlement removes its entry, so only an Unknown one records an
// Outcome.
func (p PendingCheckpoint) unknown() bool { return p.Outcome != nil }

func (p PendingCheckpoint) valid() bool {
	if !p.Intent.valid() {
		return false
	}
	if p.Outcome == nil {
		return p.Failure == nil
	}
	return p.Intent.Effect.Target() == EffectTargetDispatcher && p.Outcome.Status() == SettlementStatusUnknown && p.Outcome.ValidWithRuntimeFailure(p.Failure)
}

func (p PendingCheckpoint) inspect(epoch Epoch, program ProgramRef) PendingEffect {
	effect := PendingEffect{Request: EffectRequest{id: p.Intent.ID, epoch: epoch, program: program, effect: p.Intent.Effect}}
	if p.Failure != nil {
		effect.Failure = new(*p.Failure)
	}
	if p.Outcome != nil {
		effect.Outcome = *p.Outcome
	}
	return effect
}

func (p PendingCheckpoint) clone() PendingCheckpoint {
	if p.Outcome != nil {
		p.Outcome = new(*p.Outcome)
	}
	if p.Failure != nil {
		p.Failure = new(*p.Failure)
	}
	return p
}
