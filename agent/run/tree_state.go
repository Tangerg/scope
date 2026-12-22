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

// fold advances the history by one entry read from a log.
func (t *treeState) fold(entry Entry) (Inbox, error) {
	if err := t.admit(entry); err != nil {
		return Inbox{}, entry.rejected(err)
	}
	return t.apply(entry), nil
}

// conform checks the value entry brings to a process against the contracts of
// its bound Program. Reading history binds none and trusts the writer's check.
func (t *treeState) conform(entry Entry) (Entry, error) {
	p := t.lookup(entry.Record.process())
	if p == nil {
		return entry, nil
	}
	var err error
	switch record := entry.Record.(type) {
	case SignalAdmitted:
		record.Signal, err = p.conformSignal(record.Signal)
		entry.Record = record
	case Stepped:
		record.Transition, err = record.Transition.conform(p.program.descriptor)
		entry.Record = record
	}
	return entry, err
}

// admit proves against the current state what the writer established before
// it appended entry. It needs no bound Program.
func (t *treeState) admit(entry Entry) error {
	switch record := entry.Record.(type) {
	case Started, Activated, Checkpoint:
		// The position and epoch admitted with the entry decide these.
		return nil
	case Spawned:
		return t.admitSpawn(record)
	case ChildCanceled:
		return t.admitCancellation(record)
	}
	p, err := t.process(entry.Record.process())
	if err != nil {
		return err
	}
	switch record := entry.Record.(type) {
	case SignalAdmitted:
		return p.admitRecordedSignal(record.Signal, t.limits)
	case Stepped:
		return p.admitStep(record, t.limits)
	case EffectSettled:
		return p.admitSettlement(record)
	case ControlRequested:
		return p.admitControl(record.Kind)
	case ExecutionFailed:
		return p.admitFailure()
	case Exited:
		return p.admitExit(record)
	default:
		return ErrInvalidLog
	}
}

// verify holds a bound Definition to what the log already records of it, and
// returns the operands its re-executed Step supplies.
func (t *treeState) verify(ctx context.Context, entry Entry) (effectOperands, error) {
	switch record := entry.Record.(type) {
	case Stepped:
		return t.lookup(record.Process).verifyStep(ctx, record)
	case EffectSettled:
		p := t.lookup(record.ID.Process)
		return nil, p.validateResolution(p.pending[record.ID.Position()], record.Outcome)
	default:
		return nil, nil
	}
}

// apply is the only transition of the tree and cannot fail: a writer appends
// what it admitted, and an entry read from a log passes admit first.
func (t *treeState) apply(entry Entry) Inbox {
	var consumed Inbox
	switch record := entry.Record.(type) {
	case Started:
		t.rootProcess = newProcessState(record)
		t.startedProcesses = 1
	case Spawned:
		t.spawn(record, entry.LSN)
	case ChildCanceled:
		t.cancelChild(record)
	case SignalAdmitted:
		t.lookup(record.Process).accept(record.Signal)
	case Stepped:
		consumed = t.lookup(record.Process).advance(record)
	case EffectSettled:
		t.lookup(record.ID.Process).settle(record)
	case ControlRequested:
		t.lookup(record.Process).control(record)
	case ExecutionFailed:
		t.lookup(record.Process).terminate(record.Failure.termination())
	case Exited:
		t.exit(record)
	case Activated, Checkpoint:
		// The entry carries its epoch. A checkpoint adds nothing to its prefix.
	}
	t.head, t.epoch = entry.LSN, entry.Epoch
	return consumed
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

func (t *treeState) admitCancellation(canceled ChildCanceled) error {
	parent, err := t.process(canceled.EffectID().Process)
	if err != nil {
		return err
	}
	cancel, ok := parent.pending[canceled.Position].effect.operation.(*childCancellation)
	if !ok || cancel.Child != canceled.Process || parent.terminal.Valid() {
		return ErrInvalidChildControl
	}
	_, err = parent.child(canceled.Process)
	return err
}

func (t *treeState) cancelChild(canceled ChildCanceled) {
	parent := t.lookup(canceled.EffectID().Process)
	cancel := parent.pending[canceled.Position].effect.operation.(*childCancellation)
	t.lookup(canceled.Process).terminate(Termination{cause: TerminationCauseParentCancellation, reason: cancel.Reason})
	parent.settle(canceled.Settlement())
}

func (t *treeState) admitSpawn(spawned Spawned) error {
	parent, err := t.process(spawned.EffectID().Process)
	if err != nil {
		return err
	}
	spec, ok := parent.pending[spawned.Position].effect.ChildStart()
	key, _ := spawned.Process.Key()
	if !ok || parent.terminal.Valid() || spec.Key != key || spec.ProgramRef != spawned.Program {
		return ErrInvalidChildStart
	}
	return t.admitChild(parent, spec)
}

func (t *treeState) spawn(spawned Spawned, lsn LSN) {
	parent := t.lookup(spawned.EffectID().Process)
	spec, _ := parent.pending[spawned.Position].effect.ChildStart()
	child := newProcessState(spec.started(spawned.Process, spawned.At))
	child.spawnLSN = lsn
	// Admission proved that the grant fits.
	parent.allocated, _ = parent.started.Budget.allocate(parent.allocated, spec.Budget)
	parent.retain(spec.Key, child)
	parent.complete(spawned.Position)
	t.startedProcesses++
}

func (t *treeState) exit(exited Exited) {
	p := t.lookup(exited.Process)
	p.finish(exited.At)
	if parent, child := exited.Process.Parent(); child {
		t.lookup(parent).childExited(p)
	}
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
			if process.permitsChild(child.started.Program, child.started.Capabilities) != nil || !charge(child.spawnLSN, 0, child.started.Budget) {
				return ErrInvalidLog
			}
		}
		for _, child := range process.reaped {
			if !charge(child.SpawnLSN, child.Descendants, child.Budget) {
				return ErrInvalidLog
			}
		}
		if !t.limits.admitsChildren(children, process.activeChildren) || process.admitResources(t.limits, Usage{}, 0) != nil || !process.distinctStarts(nil, 0) {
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

func (t *treeState) walk(entries []Entry, visit func(Entry, Inbox) error) error {
	for _, entry := range entries {
		consumed, err := t.fold(entry)
		if err != nil {
			return err
		}
		if visit != nil {
			if err := visit(entry, consumed); err != nil {
				return err
			}
		}
	}
	return nil
}

func (t *treeState) advanceSnapshot(entries []Entry, visit func(Entry, Inbox) error) error {
	epoch := t.epoch
	for _, entry := range entries {
		if err := entry.admitAfter(epoch, t.limits); err != nil {
			return err
		}
		epoch = entry.Epoch
	}
	return t.walk(entries, visit)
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

// admitChild decides a child start for the writer and for its history.
func (t *treeState) admitChild(parent *processState, spec ChildSpec) error {
	if err := parent.permitsChild(spec.ProgramRef, spec.Capabilities); err != nil {
		return err
	}
	if t.startedProcesses == math.MaxUint64 {
		return ErrCounterExhausted
	}
	if parent.started.Process.Depth() >= t.limits.MaxDepth || !t.limits.admitsChildren(parent.startedChildren()+1, parent.activeChildren+1) || !t.limits.admitsTreeSize(t.startedProcesses+1) {
		return ErrResourceLimitExceeded
	}
	return parent.admitGrant(spec.Budget)
}
