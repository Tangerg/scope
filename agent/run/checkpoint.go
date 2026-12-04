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
	if len(c.Processes) == 0 {
		return false
	}
	root := c.root()
	for index, process := range c.Processes {
		if !process.valid() || process.Started.Process.Root() != root || index > 0 && c.Processes[index-1].Started.Process.compare(process.Started.Process) >= 0 {
			return false
		}
	}
	return true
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
		if parent == nil {
			return nil, ErrInvalidLog
		}
		key, _ := id.Key()
		start, ok := parent.childStarts[key]
		if !ok || start.Reaped != nil {
			return nil, ErrInvalidLog
		}
		for _, grandchild := range captured.Children {
			if grandchild.Started <= start.Started {
				return nil, ErrInvalidLog
			}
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

type StartedChild struct {
	Key     ChildKey     `json:"key"`
	Started LSN          `json:"started"`
	Reaped  *ReapedChild `json:"reaped,omitzero"`
}

// ReapedChild retains the facts lost with the child's process. Its grant remains charged
// to its parent and its descendants still count against the lifetime tree limit.
type ReapedChild struct {
	Budget      Budget `json:"budget" jsonwire:"required"`
	Descendants uint64 `json:"descendants" jsonwire:"required"`
}

func (c *ReapedChild) UnmarshalJSON(data []byte) error {
	type wire ReapedChild
	return jsonwire.DecodeInto(data, (*wire)(c))
}

func (c StartedChild) clone() StartedChild {
	if c.Reaped != nil {
		c.Reaped = new(*c.Reaped)
	}
	return c
}

type ProcessCheckpoint struct {
	Started  Started             `json:"started"`
	State    ExecutionState      `json:"state,omitzero"`
	Inbox    Inbox               `json:"inbox" jsonwire:"required"`
	Receipts []SignalReceipt     `json:"receipts" jsonwire:"required"`
	Children []StartedChild      `json:"children" jsonwire:"required"`
	Waits    []WaitCheckpoint    `json:"waits" jsonwire:"required"`
	Pending  []PendingCheckpoint `json:"pending" jsonwire:"required"`
	Usage    Usage               `json:"usage" jsonwire:"required"`
	Paused   bool                `json:"paused" jsonwire:"required"`
	Yielded  bool                `json:"yielded" jsonwire:"required"`
	Terminal *Termination        `json:"terminal,omitzero"`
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
func (p ProcessCheckpoint) valid() bool {
	if !p.Started.valid() || p.State.Valid() != (p.Terminal == nil) || !p.childrenValid() || !p.waitsAndReceiptsValid() || !p.pendingValid() || !p.inboxValid() || !p.resourcesValid() {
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

func (p ProcessCheckpoint) resourcesValid() bool {
	budget, usage := p.Started.Budget, p.Usage
	children := uint64(len(p.Children))
	return budget.covers(usage, allocation{}) && (usage.CommittedSteps != 0 || usage.PreparedEffects == 0) && usage.PreparedEffects >= children && usage.AcceptedMessages >= children
}

// childrenValid requires the canonical key order the materialization writes,
// which also rules out a key naming two children.
func (p ProcessCheckpoint) childrenValid() bool {
	for index, child := range p.Children {
		if !child.Key.Valid() || child.Started == 0 || index > 0 && p.Children[index-1].Key.String() >= child.Key.String() {
			return false
		}
	}
	return true
}

func (p ProcessCheckpoint) process() *processState {
	process := newProcessState(p.Started)
	process.inbox, process.usage = slices.Clone(p.Inbox), p.Usage
	process.paused, process.yielded = p.Paused, p.Yielded
	for _, receipt := range p.Receipts {
		process.receipts.add(receipt)
	}
	for _, child := range p.Children {
		process.childStarts[child.Key] = child.clone()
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
	p.Children = slices.Clone(p.Children)
	for index := range p.Children {
		p.Children[index] = p.Children[index].clone()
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
