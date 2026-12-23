package run

import (
	"context"
	"math"
	"strings"
)

type treeState struct {
	root             ProcessID
	limits           TreeLimits
	head             LSN
	epoch            Epoch
	startedProcesses uint64
	rootProcess      *processState
}

func newTreeState(started Started) *treeState {
	return &treeState{root: started.Process, limits: started.Limits}
}

func (t *treeState) fold(entry Entry) (Inbox, error) {
	if err := t.admit(entry); err != nil {
		return Inbox{}, entry.rejected(err)
	}
	return t.apply(entry), nil
}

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
		entry.Record, err = record.conform(p.program.descriptor)
	}
	return entry, err
}

func (t *treeState) admit(entry Entry) error {
	switch record := entry.Record.(type) {
	case Started, Activated, Checkpoint:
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
	}
	t.head, t.epoch = entry.LSN, entry.Epoch
	return consumed
}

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
	t.lookup(canceled.Process).requestTermination(Termination{cause: TerminationCauseParentCancellation, reason: cancel.Reason})
	parent.settle(canceled.EffectSettled())
}

func (t *treeState) admitSpawn(spawned Spawned) error {
	parent, err := t.process(spawned.EffectID().Process)
	if err != nil {
		return err
	}
	spec, ok := parent.pending[spawned.Position].effect.ChildStart()
	key, _ := spawned.Process.Key()
	if !ok || parent.terminal.Valid() || spec.Key != key || spec.Program != spawned.Program {
		return ErrInvalidChildStart
	}
	return t.admitChild(parent, spec)
}

func (t *treeState) spawn(spawned Spawned, lsn LSN) {
	parent := t.lookup(spawned.EffectID().Process)
	spec, _ := parent.pending[spawned.Position].effect.ChildStart()
	child := newProcessState(spec.started(spawned.Process, spawned.At))
	child.spawnLSN = lsn
	parent.allocated, _ = parent.started.Budget.allocate(parent.allocated, spec.Budget)
	parent.retain(spec.Key, child)
	parent.complete(spawned.Position)
	t.startedProcesses++
}

func (t *treeState) exit(exited Exited) {
	p := t.lookup(exited.Process)
	p.exit(exited.At)
	if parent, child := exited.Process.Parent(); child {
		t.lookup(parent).acceptExit(p)
	}
}

func (t *treeState) restoreAccounting(head LSN) error {
	claimedStarts := make(map[LSN]struct{})
	t.startedProcesses = 1
	for process := range t.rootProcess.subtree {
		depth := process.started.Process.Depth()
		children := process.startedChildren()
		if !t.limits.admitsDepth(depth) || children > 0 && depth == t.limits.MaxDepth {
			return ErrInvalidLog
		}
		charge := func(start LSN, descendants uint64, budget Budget) bool {
			if start < firstSpawnLSN || start <= process.spawnLSN || start >= head || !claim(claimedStarts, start) {
				return false
			}
			if descendants >= uint64(head-start) || descendants > 0 && depth+1 == t.limits.MaxDepth || !sumFits(uint64(head)-1, t.startedProcesses, 1, descendants) {
				return false
			}
			t.startedProcesses += 1 + descendants
			var ok bool
			process.allocated, ok = process.started.Budget.allocate(process.allocated, budget)
			return ok
		}
		for _, child := range process.children {
			if process.admitProgram(child.started.Program, child.started.Capabilities) != nil || !charge(child.spawnLSN, 0, child.started.Budget) {
				return ErrInvalidLog
			}
		}
		for _, child := range process.reaped {
			if !charge(child.SpawnLSN, child.Descendants, child.Budget) {
				return ErrInvalidLog
			}
		}
		if !t.limits.admitsChildren(children, process.activeChildren) || process.admitResources(t.limits, Usage{}, len(process.inbox.messages), len(process.inbox.signals)) != nil || !process.distinctStarts(nil, process.inbox) {
			return ErrInvalidLog
		}
		if process.exited() && !process.drained() || !t.validExits(process) {
			return ErrInvalidLog
		}
	}
	if !t.limits.admitsTreeSize(t.startedProcesses) {
		return ErrInvalidLog
	}
	return nil
}

func (t *treeState) validExits(process *processState) bool {
	var exits uint64
	for _, message := range process.inbox.messages {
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

func (t *treeState) foldAll(entries []Entry, visit func(Entry, Inbox) error) error {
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

func (t *treeState) advance(entries []Entry, visit func(Entry, Inbox) error) error {
	epoch := t.epoch
	for _, entry := range entries {
		if err := entry.admitAfter(epoch, t.limits); err != nil {
			return err
		}
		epoch = entry.Epoch
	}
	return t.foldAll(entries, visit)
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

func (t *treeState) admitChild(parent *processState, spec ChildSpec) error {
	if err := parent.admitProgram(spec.Program, spec.Capabilities); err != nil {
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
