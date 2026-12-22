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

func (c Checkpoint) process() ProcessID {
	if len(c.Processes) == 0 {
		return ProcessID{}
	}
	return c.Processes[0].Started.Process.Root()
}

func (c Checkpoint) valid() bool {
	_, err := c.admitProcesses()
	return err == nil
}

// Keep the original record unless a queued answer gained a schema proof.
// Only then does admission return a replacement process slice.
func (c Checkpoint) admitProcesses() ([]ProcessCheckpoint, error) {
	if len(c.Processes) == 0 || !c.Processes[0].Started.Process.IsRoot() {
		return nil, ErrInvalidLog
	}
	// Children precede their parent in reverse canonical order. Count each
	// resident child from its own identity when checking the parent's usage.
	retained := make(map[ProcessID]uint64)
	var owned []ProcessCheckpoint
	for index, process := range slices.Backward(c.Processes) {
		id := process.Started.Process
		if index > 0 && c.Processes[index-1].Started.Process.compare(id) >= 0 {
			return nil, ErrInvalidLog
		}
		if !process.valid(retained[id], c.Processes[0].Started.Limits) {
			return nil, ErrInvalidLog
		}
		if !process.Inbox.shares(c.Processes[index].Inbox) {
			if owned == nil {
				owned = slices.Clone(c.Processes)
			}
			owned[index] = process
		}
		delete(retained, id)
		if parent, child := id.Parent(); child {
			retained[parent]++
		} else if index != 0 {
			return nil, ErrInvalidLog
		}
	}
	if len(retained) != 0 {
		return nil, ErrInvalidLog
	}
	return owned, nil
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
		if parent == nil || parent.hasStarted(key) || parent.terminal.Valid() && !captured.Terminal.Valid() {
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
	Key         ChildKey         `json:"key"`
	SpawnLSN    LSN              `json:"spawn_lsn"`
	Budget      Budget           `json:"budget" jsonwire:"required"`
	Descendants uint64           `json:"descendants" jsonwire:"required"`
	Unknown     []UnknownEffects `json:"unknown,omitempty"`
}

func (r ReapedChild) valid(parent Started, limits TreeLimits) bool {
	if r.SpawnLSN == 0 {
		return false
	}
	if len(r.Unknown) == 0 {
		return r.Key.Valid()
	}
	child, err := parent.Process.Child(r.Key)
	if err != nil {
		return false
	}
	descendants := make(map[ProcessID]struct{})
	for i, group := range r.Unknown {
		if !child.Contains(group.Process) || !limits.admitsDepth(group.Process.Depth()) || !group.valid(parent) {
			return false
		}
		if i > 0 && r.Unknown[i-1].Process.compare(group.Process) >= 0 {
			return false
		}
		// A path also proves the existence of intermediate processes, even
		// when they left no unresolved work of their own.
		for id := group.Process; id != child && claim(descendants, id); id, _ = id.Parent() {
			if uint64(len(descendants)) > r.Descendants {
				return false
			}
		}
	}
	return true
}

func (r ReapedChild) clone() ReapedChild {
	r.Unknown = slices.Clone(r.Unknown)
	for i := range r.Unknown {
		r.Unknown[i].Effects = slices.Clone(r.Unknown[i].Effects)
	}
	return r
}

// UnknownEffects are the Effects one Process left Unknown when it exited, with
// the Program that still validates their resolution.
type UnknownEffects struct {
	Process ProcessID          `json:"process"`
	Program ProgramRef         `json:"program"`
	Effects []EffectCheckpoint `json:"effects"`
}

func (u UnknownEffects) valid(ancestor Started) bool {
	if !u.Program.Valid() || u.Program.Build() != ancestor.Program.Build() || len(u.Effects) == 0 {
		return false
	}
	var previous EffectPosition
	for _, pending := range u.Effects {
		if !pending.unknown() || !pending.validAfter(previous, u.Program, ancestor.Capabilities) {
			return false
		}
		previous = pending.Position
	}
	return true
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
	PriorReceipts  []SignalReceipt    `json:"prior_receipts" jsonwire:"required"`
	ReapedChildren []ReapedChild      `json:"reaped_children" jsonwire:"required"`
	Waits          []WaitCheckpoint   `json:"waits" jsonwire:"required"`
	Pending        []EffectCheckpoint `json:"pending" jsonwire:"required"`
	Progress       ProcessProgress    `json:"progress" jsonwire:"required"`
	Paused         bool               `json:"paused" jsonwire:"required"`
	Yielded        bool               `json:"yielded" jsonwire:"required"`
	Terminal       Termination        `json:"terminal,omitzero"`
	// ExitedAt is the only fact an Exit adds to its Terminal; the process and
	// termination it would repeat already have their owners above.
	ExitedAt time.Time `json:"exited_at,omitzero"`
}

// RestorePoint borrows Pending and Inbox. Keep the checkpoint unchanged
// for the lifetime of the view. A process without State has none to resume:
// it has ended, or Definition.Start creates it from its input again.
func (p ProcessCheckpoint) RestorePoint() RestorePoint {
	return RestorePoint{Input: p.Started.Input, State: p.State, process: p.Started.Process, pending: p.Pending, inbox: p.Inbox}
}

func (p ProcessCheckpoint) intents(yield func(EffectIntent) bool) {
	for _, pending := range p.Pending {
		if !yield(EffectIntent{ID: pending.Position.ID(p.Started.Process), Effect: pending.Effect}) {
			return
		}
	}
}

func (p *ProcessCheckpoint) UnmarshalJSON(data []byte) error {
	type wire ProcessCheckpoint
	return jsonwire.DecodeInto(data, (*wire)(p))
}

// Exactly a live process that has stepped owns ExecutionState; only a
// terminal process can have exited.
func (p *ProcessCheckpoint) valid(retained uint64, limits TreeLimits) bool {
	if !p.Started.validDeclaration() || (p.SpawnLSN == 0) != p.Started.Process.IsRoot() {
		return false
	}
	if p.State.Valid() != (!p.Terminal.Valid() && p.Progress.CommittedSteps != 0) || !p.validReapedChildren(limits) || !p.validPending() || !p.validDelivery(retained) {
		return false
	}
	if p.Terminal.Valid() && (p.Paused || p.Yielded || p.Inbox.Len() != 0) {
		return false
	}
	return p.ExitedAt.IsZero() || p.Terminal.Valid()
}

// validReceipts checks the signals that left the inbox against those still
// queued there. It adds the waits they answered to answers, whose value reports
// whether the answer is still queued.
func (p ProcessCheckpoint) validReceipts(queued map[SignalID]struct{}, answers map[WaitKey]bool) bool {
	if len(p.PriorReceipts) != 0 && !p.Terminal.Valid() && p.Progress.CommittedSteps == 0 {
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
	return true
}

func (p ProcessCheckpoint) validWaits(answers map[WaitKey]bool, activeChildren uint64) bool {
	if len(p.Waits) != 0 && (p.Terminal.Valid() || p.Progress.CommittedSteps == 0) {
		return false
	}
	offered := false
	for index, wait := range p.Waits {
		if !wait.Wait.Valid() || index > 0 && p.Waits[index-1].Wait.compare(wait.Wait) >= 0 {
			return false
		}
		if queued, answered := answers[wait.Wait.Key]; answered && (!queued || wait.Pending) {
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

// A position cannot reference a future Step or exceed the total number
// of Effects this process prepared.
func (p ProcessCheckpoint) prepared(pos EffectPosition) bool {
	return pos.Step <= p.Progress.CommittedSteps && uint64(pos.Index) < p.Progress.preparedEffects(len(p.Pending))
}

func (p ProcessCheckpoint) validPending() bool {
	var previous EffectPosition
	for _, pending := range p.Pending {
		if !p.prepared(pending.Position) || !pending.validAfter(previous, p.Started.Program, p.Started.Capabilities) {
			return false
		}
		previous = pending.Position
	}
	return true
}

// validDelivery also keeps the checked form of every queued answer, so the
// process restored from this checkpoint does not check it against its wait again.
func (p *ProcessCheckpoint) validDelivery(retained uint64) bool {
	signals := make(map[SignalID]struct{}, p.Inbox.signalCount())
	answers := make(map[WaitKey]bool)
	effects := make(map[EffectID]struct{})
	children := make(map[ProcessID]struct{})
	var exits uint64
	original := p.Inbox
	for index, message := range original.All {
		switch value := message.(type) {
		case Signal:
			if !claim(signals, value.ID()) {
				return false
			}
			if key := value.Wait(); key.Valid() {
				if answers[key] {
					return false
				}
				answer, err := p.admitAnswer(value)
				if err != nil {
					return false
				}
				p.Inbox.retainCheck(original, index, answer)
				answers[key] = true
			}
		case Completion:
			if !p.owes(value) || !claim(effects, value.Effect) {
				return false
			}
		case Exit:
			if !p.owns(value.Child) || !claim(children, value.Child) {
				return false
			}
			exits++
		case StartRejection:
			if !p.owns(value.Child) || !claim(children, value.Child) {
				return false
			}
		default:
			return false
		}
	}
	// A Completion and a StartRejection each settled an Effect that no child started.
	unread := uint64(len(effects)) + uint64(len(children)) - exits
	if exits > retained || !p.validResources(retained, retained-exits, uint64(len(signals)), unread) {
		return false
	}
	return p.validReceipts(signals, answers) && p.validWaits(answers, retained-exits)
}

func (p ProcessCheckpoint) owns(child ProcessID) bool {
	parent, ok := child.Parent()
	return ok && parent == p.Started.Process
}

// claim records key and reports whether it was not already present.
func claim[K comparable](seen map[K]struct{}, key K) bool {
	if _, duplicate := seen[key]; duplicate {
		return false
	}
	seen[key] = struct{}{}
	return true
}

func (p ProcessCheckpoint) admitAnswer(signal Signal) (Signal, error) {
	index, found := slices.BinarySearchFunc(p.Waits, signal.Wait(), func(wait WaitCheckpoint, key WaitKey) int {
		return wait.Wait.compareKey(key)
	})
	if !found {
		return Signal{}, ErrInvalidLog
	}
	payload, err := p.Waits[index].Wait.AdmitAnswer(signal.payload)
	signal.payload = payload
	return signal, err
}

// owes requires an undelivered completion to settle an Effect this
// process prepared and no longer holds as pending.
func (p ProcessCheckpoint) owes(completion Completion) bool {
	pos := completion.Effect.Position()
	if completion.Effect.Process != p.Started.Process || !p.prepared(pos) {
		return false
	}
	_, pending := slices.BinarySearchFunc(p.Pending, pos, func(pending EffectCheckpoint, other EffectPosition) int { return pending.Position.Compare(other) })
	return !pending
}

func (p ProcessCheckpoint) validResources(retained, active, queuedSignals, unread uint64) bool {
	reaped := uint64(len(p.ReapedChildren))
	signals := uint64(len(p.PriorReceipts)) + queuedSignals
	completed := p.Progress.CompletedEffects
	// Each started child required a completed start. Even pending effects
	// and children still running have reserved a future message.
	if completed < retained+reaped+unread || !sumFits(math.MaxUint64, completed, uint64(len(p.Pending)), signals) {
		return false
	}
	usage := p.Progress.usage(len(p.Pending), signals, active)
	return (usage.CommittedSteps != 0 || usage.PreparedEffects == 0) && p.Started.Budget.covers(usage, allocation{}, 0)
}

func (p ProcessCheckpoint) validReapedChildren(limits TreeLimits) bool {
	for index, child := range p.ReapedChildren {
		if !child.valid(p.Started, limits) || index > 0 && p.ReapedChildren[index-1].Key.String() >= child.Key.String() {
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
		process.prepare(pending.Position, pending.Effect, pending.Outcome, len(p.Pending))
	}
	process.terminal = p.Terminal
	if !p.ExitedAt.IsZero() {
		process.exit(p.ExitedAt)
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
type EffectCheckpoint struct {
	Position EffectPosition `json:"position"`
	Effect   Effect         `json:"effect"`
	Outcome  Settlement     `json:"outcome,omitzero"`
}

func (e EffectCheckpoint) unknown() bool { return e.Outcome.Status() == SettlementStatusUnknown }

func (e EffectCheckpoint) validAfter(previous EffectPosition, program ProgramRef, grant CapabilitySet) bool {
	if !e.Position.Valid() || previous.Compare(e.Position) >= 0 || !e.Effect.Valid() || program.admitEffect(e.Effect, grant) != nil {
		return false
	}
	return !e.Outcome.Valid() || e.unknown() && e.Effect.Target() == EffectTargetDispatcher
}

func (e EffectCheckpoint) inspect(epoch Epoch, process ProcessID, program ProgramRef) PendingEffect {
	return PendingEffect{
		Request: EffectRequest{id: e.Position.ID(process), epoch: epoch, program: program, effect: e.Effect},
		Outcome: e.Outcome,
	}
}
