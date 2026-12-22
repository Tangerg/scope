package run

import (
	"context"
	"math"
	"strings"
)

// Records are the only input to this materialization. Scheduling, inspection and
// recovery share this fold so none can advance membership or progress alone.
type treeState struct {
	root             ProcessID
	limits           TreeLimits
	head             LSN
	epoch            Epoch
	startedProcesses uint64
	rootProcess      *processState
}

// The root declaration fixes the tree's identity and limits, including
// the byte budget of the first record itself.
func newTreeState(started Started) *treeState {
	return &treeState{root: started.Process, limits: started.Limits}
}

// The writer admits inputs before append. History must prove the same
// invariants. Only recovery also has a bound Definition to re-execute.
type foldMode uint8

const (
	inspectHistory foldMode = iota
	replayHistory
	commitAdmitted
)

func (t *treeState) apply(entry Entry) (Inbox, error) {
	return t.foldEntry(context.Background(), entry, inspectHistory, t.spawn)
}

func (t *treeState) foldEntry(ctx context.Context, entry Entry, mode foldMode, spawn func(Spawned, LSN) error) (Inbox, error) {
	var consumed Inbox
	var err error
	switch value := entry.Record.(type) {
	case Started:
		t.rootProcess = newProcessState(value)
		t.startedProcesses = 1
	case Spawned:
		err = spawn(value, entry.LSN)
	case ChildCanceled:
		err = t.cancelChild(value)
	case Activated, Checkpoint:
		// The entry carries its epoch. A checkpoint adds nothing to its prefix.
	case Exited:
		err = t.exit(value)
	default:
		p := t.lookup(recordProcess(value))
		if p == nil {
			err = ErrProcessNotFound
			break
		}
		consumed, err = p.applyRecord(ctx, entry, t.limits, mode)
		if err != nil {
			return Inbox{}, err
		}
	}
	if err != nil {
		return Inbox{}, entry.rejected(err)
	}
	t.head, t.epoch = entry.LSN, entry.Epoch
	return consumed, nil
}

// lookup follows the durable child keys from the root. Reaping removes the
// single edge by which the runtime can reach that child.
func (t *treeState) lookup(id ProcessID) *processState {
	root, path, child := strings.Cut(id.path, pathSeparator)
	if root != t.root.path {
		return nil
	}
	p := t.rootProcess
	if child {
		for key := range strings.SplitSeq(path, pathSeparator) {
			if p == nil {
				break
			}
			p = p.children[ChildKey{identity{key}}]
		}
	}
	return p
}

func (t *treeState) process(id ProcessID) (*processState, error) {
	p := t.lookup(id)
	if p == nil {
		return nil, ErrProcessNotFound
	}
	return p, nil
}

func (t *treeState) cancelChild(canceled ChildCanceled) error {
	id := canceled.EffectID()
	parent, err := t.process(id.Process)
	if err != nil {
		return err
	}
	pending := parent.pending[canceled.Position]
	cancel, ok := pending.effect.operation.(*childCancellation)
	if !ok || cancel.Child != canceled.Process || parent.terminal.Valid() {
		return ErrInvalidChildControl
	}
	child, err := parent.child(canceled.Process)
	if err != nil {
		return err
	}
	child.terminate(Termination{cause: TerminationCauseParentCancellation, reason: cancel.Reason})
	parent.settle(pending, canceled.Settlement())
	return nil
}

func (t *treeState) spawn(spawned Spawned, lsn LSN) error {
	id := spawned.EffectID()
	parent, err := t.process(id.Process)
	if err != nil {
		return err
	}
	pending := parent.pending[spawned.Position]
	spec, ok := pending.effect.ChildStart()
	key, _ := spawned.Process.Key()
	if !ok || parent.terminal.Valid() || spec.Key != key || spec.ProgramRef != spawned.Program {
		return ErrInvalidChildStart
	}
	allocated, err := t.admitChild(parent, spec)
	if err != nil {
		return err
	}
	return t.adopt(parent, spec, allocated, spawned, lsn)
}

func (t *treeState) adopt(parent *processState, spec ChildSpec, allocated allocation, spawned Spawned, lsn LSN) error {
	settled, err := spawned.settlement()
	if err != nil {
		return err
	}
	started := Started{Process: spawned.Process, Program: spec.ProgramRef, Input: spec.Input, Budget: spec.Budget, Capabilities: spec.Capabilities, At: spawned.At}
	child := newProcessState(started)
	child.spawnLSN = lsn
	parent.allocated = allocated
	parent.retain(spec.Key, child)
	t.startedProcesses++
	parent.settle(parent.pending[spawned.Position], settled)
	return nil
}

func (t *treeState) exit(exited Exited) error {
	p, err := t.process(exited.Process)
	if err != nil {
		return err
	}
	if p.exited() || !p.drained() || !p.terminal.equal(exited.Termination) {
		return ErrInvalidLog
	}
	p.finish(exited.At)
	if parent, child := exited.Process.Parent(); child {
		t.lookup(parent).childExited(p)
	}
	return nil
}

// Each child start contributes one process and one grant. Only a reaped
// subtree needs to carry history that its retained members cannot supply.
func (t *treeState) restoreAccounting(cut LSN) error {
	claimedStarts := make(map[LSN]struct{})
	t.startedProcesses = 1
	for process := range t.rootProcess.subtree {
		depth := process.started.Process.Depth()
		children := process.startedChildren()
		if !t.limits.admitsDepth(depth) || children > 0 && depth == t.limits.MaxDepth {
			return ErrInvalidLog
		}
		charge := func(start LSN, descendants uint64, budget Budget) bool {
			// The root Start, activation, and spawning Step precede every child Start.
			if start < 4 || start <= process.spawnLSN || start >= cut || !claim(claimedStarts, start) {
				return false
			}
			if descendants >= uint64(cut-start) || descendants > 0 && depth+1 == t.limits.MaxDepth || !resourceQuantitiesFit(uint64(cut)-1, t.startedProcesses, 1, descendants) {
				return false
			}
			t.startedProcesses += 1 + descendants
			var ok bool
			process.allocated, ok = process.started.Budget.allocate(process.allocated, budget)
			return ok
		}
		for _, child := range process.children {
			if process.permitsChild(child.started.childSpec()) != nil || !charge(child.spawnLSN, 0, child.started.Budget) {
				return ErrInvalidLog
			}
		}
		for _, child := range process.reaped {
			if !charge(child.SpawnLSN, child.Descendants, child.Budget) {
				return ErrInvalidLog
			}
		}
		if !t.limits.admitsChildren(children, process.activeChildren) || process.admitResources(t.limits, Usage{}, 0, 0) != nil {
			return ErrInvalidLog
		}
		if process.exited() && !process.drained() || !t.checkpointExitsValid(process) {
			return ErrInvalidLog
		}
	}
	if !t.limits.admitsTreeSize(t.startedProcesses) {
		return ErrInvalidLog
	}
	return nil
}

func (t *treeState) checkpointExitsValid(process *processState) bool {
	var exits uint64
	for _, message := range process.inbox().All {
		if exit, ok := message.(Exit); ok {
			child := t.lookup(exit.Child)
			if child == nil || !child.exited() || !exit.Termination.equal(child.terminal) {
				return false
			}
			exits++
		}
	}
	return exits == uint64(len(process.children))-process.activeChildren
}

// snapshotError names the process whose Execution could not be captured, so
// that its failure stays its own.
type snapshotError struct {
	process *processState
	cause   error
}

func (s *snapshotError) Error() string { return s.cause.Error() }

func (s *snapshotError) Unwrap() error { return s.cause }

func (t *treeState) checkpoint() (Checkpoint, error) {
	var value Checkpoint
	members := t.rootProcess.orderedSubtree()
	value.Processes = make([]ProcessCheckpoint, 0, len(members))
	for _, p := range members {
		process, err := p.checkpoint()
		if err != nil {
			return Checkpoint{}, &snapshotError{process: p, cause: err}
		}
		value.Processes = append(value.Processes, process)
	}
	return value, nil
}

// reapedSubtree finds the reaped ancestor-or-self of process whose parent is
// still live, with the LSN at which that parent started it.
func (t *treeState) reapedSubtree(process ProcessID) (ProcessID, LSN, bool) {
	for subtree := process; ; {
		parentID, child := subtree.Parent()
		if !child {
			return ProcessID{}, 0, false
		}
		if parent := t.lookup(parentID); parent != nil {
			key, _ := subtree.Key()
			reaped, ok := parent.reaped[key]
			return subtree, reaped.SpawnLSN, ok
		}
		subtree = parentID
	}
}

func (t *treeState) walk(entries []Entry, visit func(Entry, Inbox) error) (*treeState, error) {
	for _, entry := range entries {
		consumed, err := t.apply(entry)
		if err != nil {
			return nil, err
		}
		if visit != nil {
			if err := visit(entry, consumed); err != nil {
				return nil, err
			}
		}
	}
	return t, nil
}

func (t *treeState) advanceSnapshot(entries []Entry, visit func(Entry, Inbox) error) error {
	epoch := t.epoch
	for _, entry := range entries {
		if err := entry.admitAfter(epoch, t.limits); err != nil {
			return err
		}
		epoch = entry.Epoch
	}
	_, err := t.walk(entries, visit)
	return err
}

func (t *treeState) inspect() TreeInspection {
	view := TreeInspection{Root: t.root, Head: t.head, Epoch: t.epoch}
	members := t.rootProcess.orderedSubtree()
	view.Processes = make([]ProcessInspection, 0, len(members))
	for _, p := range members {
		view.Processes = append(view.Processes, p.inspect(t.epoch))
	}
	return view
}

// admitChild returns the parent's cumulative allocation if the start commits.
func (t *treeState) admitChild(parent *processState, spec ChildSpec) (allocation, error) {
	if err := parent.permitsChild(spec); err != nil {
		return allocation{}, err
	}
	if parent.adopted(spec.Key) {
		return allocation{}, ErrInvalidChildStart
	}
	if t.startedProcesses == math.MaxUint64 {
		return allocation{}, ErrCounterExhausted
	}
	if parent.started.Process.Depth() >= t.limits.MaxDepth || !t.limits.admitsChildren(parent.startedChildren()+1, parent.activeChildren+1) || !t.limits.admitsTreeSize(t.startedProcesses+1) {
		return allocation{}, ErrResourceLimitExceeded
	}
	return parent.childGrant(spec.Budget)
}
