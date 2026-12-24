package run

import (
	"fmt"
	"slices"
	"time"

	"github.com/Tangerg/scope/agent/internal/jsonwire"
)

// Checkpoint is the state of a tree after every record before it. Recovery
// starts at the newest one and does not read what precedes it.
//
// Its lists are sorted by the key of their members, and no key occurs twice.
// Its counts include what its lists name and stay within its limits and
// Budgets.
type Checkpoint struct {
	// StartedProcesses counts every process the tree has started, also those
	// that have left it.
	StartedProcesses uint64              `json:"started_processes" jsonwire:"required"`
	Processes        []ProcessCheckpoint `json:"processes"`
}

func (Checkpoint) recordKind() RecordKind { return RecordKindCheckpoint }

func (c Checkpoint) process() ProcessID {
	if len(c.Processes) == 0 {
		return ProcessID{}
	}
	return c.Processes[0].Started.Process
}

func (c Checkpoint) valid() bool {
	return c.process().IsRoot() && validSet(c.Processes, ProcessCheckpoint.compare)
}

func validSet[T interface{ valid() bool }](members []T, compare func(a, b T) int) bool {
	for index, member := range members {
		if !member.valid() || index > 0 && compare(members[index-1], member) >= 0 {
			return false
		}
	}
	return true
}

func (c Checkpoint) tree(head LSN, epoch Epoch) (*treeState, error) {
	state := newTreeState(c.Processes[0].Started)
	state.head, state.epoch, state.startedProcesses = head, epoch, c.StartedProcesses
	for index, captured := range c.Processes {
		id := captured.Started.Process
		process, err := captured.process()
		if err != nil {
			return nil, fmt.Errorf("%w: process %s: %w", ErrInvalidLog, id, err)
		}
		if index == 0 {
			state.rootProcess = process
			continue
		}
		parentID, _ := id.Parent()
		key, _ := id.Key()
		parent := state.lookup(parentID)
		if parent == nil || parent.hasStarted(key) {
			return nil, fmt.Errorf("%w: process %s has no place in its tree", ErrInvalidLog, id)
		}
		parent.retain(process)
	}
	named := uint64(len(c.Processes))
	for member := range state.rootProcess.subtree {
		id := member.started.Process
		if member.exited() && !member.drained() {
			return nil, fmt.Errorf("%w: process %s exited with work left", ErrInvalidLog, id)
		}
		if !member.accounted() {
			return nil, fmt.Errorf("%w: process %s holds more than its progress counts", ErrInvalidLog, id)
		}
		if err := member.admitResources(state.limits, Usage{}, len(member.inbox.messages), len(member.inbox.signals)); err != nil {
			return nil, fmt.Errorf("%w: process %s: %w", ErrInvalidLog, id, err)
		}
		for _, child := range member.reaped {
			named += child.namedProcesses()
		}
	}
	if c.StartedProcesses < named {
		return nil, fmt.Errorf("%w: the tree names %d processes and counts %d", ErrInvalidLog, named, c.StartedProcesses)
	}
	if !state.limits.admitsTreeSize(c.StartedProcesses) {
		return nil, fmt.Errorf("%w: %d processes started: %w", ErrInvalidLog, c.StartedProcesses, ErrResourceLimitExceeded)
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

// ReapedChild is what a Checkpoint keeps of a child that has left the tree.
// SpawnLSN is where the log starts to describe it. Budget stays charged to the
// parent. Unknown lists the Effects its subtree exited with Unknown.
type ReapedChild struct {
	Key      ChildKey         `json:"key"`
	SpawnLSN LSN              `json:"spawn_lsn"`
	Budget   Budget           `json:"budget" jsonwire:"required"`
	Unknown  []UnknownEffects `json:"unknown" jsonwire:"required"`
}

func (r ReapedChild) valid() bool {
	return r.Key.Valid() && r.SpawnLSN != 0 && validSet(r.Unknown, UnknownEffects.compare)
}

func (r ReapedChild) compare(other ReapedChild) int { return r.Key.compare(other.Key) }

func (r ReapedChild) namedProcesses() uint64 {
	named := uint64(1)
	var previous []ChildKey
	for _, unknown := range r.Unknown {
		shared := 0
		for shared < min(len(previous), len(unknown.Path)) && previous[shared] == unknown.Path[shared] {
			shared++
		}
		named += uint64(len(unknown.Path) - shared)
		previous = unknown.Path
	}
	return named
}

func (r ReapedChild) clone() ReapedChild {
	r.Unknown = slices.Clone(r.Unknown)
	for i := range r.Unknown {
		r.Unknown[i].Path = slices.Clone(r.Unknown[i].Path)
		r.Unknown[i].Effects = slices.Clone(r.Unknown[i].Effects)
	}
	return r
}

func (r *ReapedChild) UnmarshalJSON(data []byte) error {
	type wire ReapedChild
	return jsonwire.DecodeInto(data, (*wire)(r))
}

// UnknownEffects are the Effects a process exited with Unknown. Path leads to
// that process from the ReapedChild, and is empty for the ReapedChild itself.
type UnknownEffects struct {
	Path    []ChildKey      `json:"path" jsonwire:"required"`
	Program ProgramRef      `json:"program"`
	Effects []UnknownEffect `json:"effects"`
}

func (u UnknownEffects) valid() bool {
	for _, key := range u.Path {
		if !key.Valid() {
			return false
		}
	}
	return u.Program.Valid() && len(u.Effects) != 0 && validSet(u.Effects, UnknownEffect.compare)
}

func (u UnknownEffects) compare(other UnknownEffects) int {
	return slices.CompareFunc(u.Path, other.Path, ChildKey.compare)
}

func (u UnknownEffects) below(parent ChildKey) UnknownEffects {
	u.Path = slices.Concat([]ChildKey{parent}, u.Path)
	return u
}

func (u UnknownEffects) process(reaped ProcessID) ProcessID {
	for _, key := range u.Path {
		reaped, _ = reaped.Child(key)
	}
	return reaped
}

func (u *UnknownEffects) UnmarshalJSON(data []byte) error {
	type wire UnknownEffects
	return jsonwire.DecodeInto(data, (*wire)(u))
}

// UnknownEffect is an Effect whose process has exited, so that its Unknown
// Outcome is final.
type UnknownEffect struct {
	Position EffectPosition `json:"position"`
	Effect   Effect         `json:"effect"`
	Outcome  Settlement     `json:"outcome"`
}

func (u UnknownEffect) valid() bool { return u.Outcome.Valid() && EffectCheckpoint(u).valid() }

func (u UnknownEffect) compare(other UnknownEffect) int { return u.Position.Compare(other.Position) }

type ProcessCheckpoint struct {
	Started Started `json:"started"`
	// SpawnLSN is the position of the process's Spawned, or zero for the root.
	SpawnLSN LSN            `json:"spawn_lsn,omitzero"`
	State    ExecutionState `json:"state,omitzero"`
	Inbox    Inbox          `json:"inbox" jsonwire:"required"`
	// PriorReceipts are the receipts of the Signals that have left Inbox.
	PriorReceipts      []SignalReceipt    `json:"prior_receipts" jsonwire:"required"`
	ReapedChildren     []ReapedChild      `json:"reaped_children" jsonwire:"required"`
	Waits              []WaitCheckpoint   `json:"waits" jsonwire:"required"`
	Pending            []EffectCheckpoint `json:"pending" jsonwire:"required"`
	Progress           ProcessProgress    `json:"progress" jsonwire:"required"`
	Paused             bool               `json:"paused" jsonwire:"required"`
	Yielded            bool               `json:"yielded" jsonwire:"required"`
	WakeAt             time.Time          `json:"wake_at,omitzero"`
	TerminationRequest TerminationRequest `json:"termination_request,omitzero"`
	Terminal           Termination        `json:"terminal,omitzero"`
	// ExitedAt is zero while a process with a Terminal waits for its subtree to
	// exit.
	ExitedAt time.Time `json:"exited_at,omitzero"`
}

func (p *ProcessCheckpoint) UnmarshalJSON(data []byte) error {
	type wire ProcessCheckpoint
	return jsonwire.DecodeInto(data, (*wire)(p))
}

func (p ProcessCheckpoint) valid() bool {
	return p.Started.validDeclaration() && p.Started.Process.IsRoot() == (p.SpawnLSN == 0) && (p.ExitedAt.IsZero() || p.Terminal.Valid()) &&
		validSet(p.PriorReceipts, SignalReceipt.compare) && validSet(p.ReapedChildren, ReapedChild.compare) &&
		validSet(p.Waits, WaitCheckpoint.compare) && validSet(p.Pending, EffectCheckpoint.compare)
}

func (p ProcessCheckpoint) compare(other ProcessCheckpoint) int {
	return p.Started.Process.compare(other.Started.Process)
}

func (p ProcessCheckpoint) process() (*processState, error) {
	process := newProcessState(p.Started)
	process.spawnLSN = p.SpawnLSN
	process.inbox, process.progress = p.Inbox.clone(), p.Progress
	process.paused, process.yielded, process.wakeAt, process.request = p.Paused, p.Yielded, p.WakeAt, p.TerminationRequest
	if err := process.receipts.restore(p.PriorReceipts, p.Inbox); err != nil {
		return nil, err
	}
	if len(p.ReapedChildren) > 0 {
		process.reaped = make(map[ChildKey]ReapedChild, len(p.ReapedChildren))
		for _, child := range p.ReapedChildren {
			process.reaped[child.Key] = child.clone()
			process.granted = process.granted.add(child.Budget)
		}
	}
	if len(p.Waits) != 0 {
		process.waits = make(map[WaitKey]waitBinding, len(p.Waits))
		for _, wait := range p.Waits {
			binding := waitBinding{wait: wait.Wait}
			if wait.Pending {
				binding.offeredStep = p.Progress.CommittedSteps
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
	if process.stateful() != p.State.Valid() {
		return nil, fmt.Errorf("%w: only a process that has stepped and not ended holds one", ErrInvalidExecutionState)
	}
	return process, nil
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

// TerminationRequest is what a process with a TerminationGrace was asked to end
// with. Step is the first Step that received the request, or zero before that.
// Effects of earlier Steps are canceled and never dispatched again.
type TerminationRequest struct {
	Termination Termination `json:"termination"`
	Step        uint64      `json:"step,omitzero"`
}

func (t *TerminationRequest) UnmarshalJSON(data []byte) error {
	type wire TerminationRequest
	value, err := jsonwire.Decode[wire](data)
	if err != nil {
		return err
	}
	if !value.Termination.requestable() {
		return ErrInvalidTermination
	}
	*t = TerminationRequest(value)
	return nil
}

func (t TerminationRequest) Valid() bool { return t.Termination.Valid() }

func (t TerminationRequest) withdraws(pos EffectPosition) bool {
	return t.Valid() && (t.Step == 0 || pos.Step < t.Step)
}

func (t TerminationRequest) admits(step Stepped) bool {
	return step.Terminating && t.Valid() || !step.Terminating && t.Step == 0
}

// WaitCheckpoint is a Wait whose answer the process has not received. Pending
// is false while the process has withdrawn it.
type WaitCheckpoint struct {
	Wait    Wait `json:"wait"`
	Pending bool `json:"pending" jsonwire:"required"`
}

func (w WaitCheckpoint) valid() bool { return w.Wait.Valid() }

func (w WaitCheckpoint) compare(other WaitCheckpoint) int { return w.Wait.compare(other.Wait) }

func (w *WaitCheckpoint) UnmarshalJSON(data []byte) error {
	type wire WaitCheckpoint
	return jsonwire.DecodeInto(data, (*wire)(w))
}

// EffectCheckpoint is an Effect without a definite outcome. Outcome is set once
// it has settled Unknown.
type EffectCheckpoint struct {
	Position EffectPosition `json:"position"`
	Effect   Effect         `json:"effect"`
	Outcome  Settlement     `json:"outcome,omitzero"`
}

func (e EffectCheckpoint) valid() bool {
	return e.Position.Valid() && e.Effect.Valid() && (!e.Outcome.Valid() || e.Outcome.Status() == SettlementStatusUnknown)
}

func (e EffectCheckpoint) compare(other EffectCheckpoint) int {
	return e.Position.Compare(other.Position)
}

func (e EffectCheckpoint) inspect(epoch Epoch, process ProcessID, program ProgramRef) PendingEffect {
	return PendingEffect{
		Request: EffectRequest{id: e.Position.ID(process), epoch: epoch, program: program, effect: e.Effect},
		Outcome: e.Outcome,
	}
}
