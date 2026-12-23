package run

import (
	"fmt"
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
//
// Its lists are sets: the members stand in ascending order of the key that names
// them, so a key cannot have two values. An Inbox keeps the order of delivery
// instead, and holds one answer to each thing awaited.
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
	root := c.process()
	return root.IsRoot() && c.Processes[0].Started.Process == root && validSet(c.Processes, ProcessCheckpoint.compare) &&
		!slices.ContainsFunc(c.Processes, func(p ProcessCheckpoint) bool { return p.Started.Process.Root() != root })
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
	state.head, state.epoch = head, epoch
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
	for member := range state.rootProcess.subtree {
		state.startedProcesses += 1 + member.reapedProcesses()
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

func (r ReapedChild) valid() bool {
	return r.Key.Valid() && r.SpawnLSN != 0 && validSet(r.Unknown, UnknownEffects.compare)
}

func (r ReapedChild) compare(other ReapedChild) int {
	return strings.Compare(r.Key.String(), other.Key.String())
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

func (u UnknownEffects) valid() bool {
	return u.Process.Valid() && u.Program.Valid() && validSet(u.Effects, EffectCheckpoint.compare)
}

func (u UnknownEffects) compare(other UnknownEffects) int { return u.Process.compare(other.Process) }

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
	// ExitedAt is the only fact an Exit adds to its Terminal; the process and
	// termination it would repeat already have their owners above.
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
			process.grant(child.Budget)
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

// TerminationRequest is the Termination a graceful process was asked for and has
// not answered yet. Step is the first Step whose Turn carried it, zero while no
// Step has: Effects declared earlier are canceled and never dispatched again.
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

// WaitCheckpoint keeps a contract across withdrawal and while its answer
// is queued. After consumption only the SignalReceipt closes the key.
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

// A pending effect has no outcome before dispatch. A definite outcome
// removes it, leaving only unknown outcomes in the pending set.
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
