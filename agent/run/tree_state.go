package run

import (
	"context"
	"fmt"
	"iter"
	"math"
	"slices"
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
	unsettledChild   ProcessID
}

// The root declaration fixes the tree's identity and limits, including
// the byte budget of the first record itself.
func newTreeState(started Started) *treeState {
	return &treeState{root: started.Process, limits: started.Limits}
}

// apply advances a contiguous, structurally admitted entry. Batch assigns
// positions on commit, and Log or the Store reader checks them before replay.
func (t *treeState) apply(entry Entry) (Inbox, error) {
	// Usage is the one counting rule: a record whose contribution would exhaust
	// its owner's counter is rejected before any of its transition applies.
	counted, usage, err := t.countUsage(entry.Record)
	if err != nil {
		return nil, fmt.Errorf("%w: record %d: %w", ErrInvalidLog, entry.LSN, err)
	}
	consumed, err := t.applyRecord(entry)
	if err != nil {
		return nil, fmt.Errorf("%w: record %d: %w", ErrInvalidLog, entry.LSN, err)
	}
	if counted != nil {
		counted.usage = usage
	}
	t.head, t.epoch = entry.LSN, entry.Epoch
	return consumed, nil
}

// countUsage returns the owner a record charges and its usage after the charge.
// Transitions read the usage before the record, so the charge lands after them.
func (t *treeState) countUsage(record Record) (*processState, Usage, error) {
	owner, increment := UsageFromRecord(record)
	if !owner.Valid() {
		return nil, Usage{}, nil
	}
	process, err := t.process(owner)
	if err != nil {
		return nil, Usage{}, err
	}
	usage, err := process.usage.add(increment)
	if err != nil {
		return nil, Usage{}, err
	}
	return process, usage, nil
}

func (t *treeState) applyRecord(entry Entry) (Inbox, error) {
	record := entry.Record
	if err := t.admitDuringChildStart(record); err != nil {
		return nil, err
	}
	switch value := record.(type) {
	case Started:
		return nil, t.start(value, entry.LSN)
	case Activated:
		// The admitted entry already carries the writer epoch.
		return nil, nil
	case EffectSettled:
		return nil, t.settle(value)
	case Exited:
		return nil, t.exit(value)
	case Reaped:
		return nil, t.reap(value)
	case ControlRequested:
		return nil, t.control(value)
	case Checkpoint:
		// A checkpoint materializes its own prefix; folding the prefix already
		// produced that state, so the record adds nothing to replay.
		return nil, nil
	case SignalAdmitted, Stepped, ExecutionFailed:
		return t.applyToProcess(value)
	default:
		return nil, ErrInvalidLog
	}
}

// admitDuringChildStart enforces that a child's Started is committed together
// with the settlement of the child start that requested it, and nothing else.
func (t *treeState) admitDuringChildStart(record Record) error {
	if !t.unsettledChild.Valid() {
		return nil
	}
	if settled, ok := record.(EffectSettled); !ok || settled.Outcome.Status() != SettlementStatusSucceeded {
		return ErrInvalidLog
	}
	return nil
}

// applyToProcess applies a record that changes only the process it names.
func (t *treeState) applyToProcess(record Record) (Inbox, error) {
	p, err := t.process(recordProcess(record))
	if err != nil {
		return nil, err
	}
	switch value := record.(type) {
	case SignalAdmitted:
		return nil, p.admit(value.Signal, t.limits)
	case Stepped:
		return p.advance(value, t.limits)
	case ExecutionFailed:
		return nil, p.failExecution(value.Failure)
	default:
		return nil, ErrInvalidLog
	}
}

// verifyStep re-executes a committed Step against the restored Execution. A
// different Transition proves the Definition is not deterministic over its
// inputs, so continuing would diverge from what the log already promised.
func (t *treeState) verifyStep(ctx context.Context, stepped Stepped) error {
	p := t.lookup(stepped.Process)
	if p == nil || p.execution == nil || int(stepped.Delivered) > len(p.inbox) {
		return ErrInvalidLog
	}
	turn := Turn{Process: stepped.Process, Step: stepped.Step, Messages: slices.Clone([]Message(p.inbox[:stepped.Delivered]))}
	transition, err := stepExecution(restoreContext{Context: ctx}, p.execution, turn)
	if ctxErr := ctx.Err(); err != nil && ctxErr != nil {
		return ctxErr
	}
	if err != nil || !transition.equal(stepped.Transition) {
		return fmt.Errorf("%w: process %s step %d", ErrNondeterministicStep, stepped.Process, stepped.Step)
	}
	return nil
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

func (t *treeState) child(parent, id ProcessID) (*processState, error) {
	ancestor, ok := id.Parent()
	child := t.lookup(id)
	if !ok || ancestor != parent || child == nil {
		return nil, ErrInvalidChildControl
	}
	return child, nil
}

func (t *treeState) settle(settled EffectSettled) error {
	process, err := t.process(settled.ID.Process)
	if err != nil {
		return err
	}
	pending, err := process.settleable(settled.ID)
	if err != nil {
		return err
	}
	effect := pending.effect
	// Only a replay can produce another Unknown. A host resolution must be definite.
	if pending.unknown.Valid() && settled.Outcome.Status() == SettlementStatusUnknown && !effect.permitsReplay() {
		return ErrEffectReplayForbidden
	}
	if effect.Target() == EffectTargetFramework {
		switch settled.Outcome.Status() {
		case SettlementStatusUnknown:
			return ErrInvalidLog
		case SettlementStatusSucceeded:
			if err := t.confirmFrameworkEffect(settled.ID.Process, effect, settled.Outcome); err != nil {
				return err
			}
		}
	}
	if t.unsettledChild.Valid() {
		return ErrInvalidLog
	}
	process.settle(pending, settled)
	return nil
}

func (t *treeState) confirmFrameworkEffect(parent ProcessID, effect Effect, outcome Settlement) error {
	if start, ok := effect.operation.(*ChildSpec); ok {
		child, _, err := outcome.ChildStartResult()
		if err != nil || child != t.unsettledChild {
			return ErrInvalidChildStart
		}
		expected, err := parent.Child(start.Key)
		if err != nil || child != expected {
			return ErrInvalidChildStart
		}
		t.unsettledChild = ProcessID{}
		return nil
	}
	if _, err := outcome.payload.Decode[struct{}](); err != nil {
		return ErrInvalidChildControl
	}
	if signal, ok := effect.operation.(*childSignal); ok {
		child, err := t.child(parent, signal.Child)
		if err != nil {
			return err
		}
		receipt, exists := child.receipts.byID[signal.Signal.ID]
		if !exists {
			return ErrInvalidChildControl
		}
		if err := receipt.confirm(signal.Signal); err != nil {
			return fmt.Errorf("%w: %w", ErrInvalidChildControl, err)
		}
		return nil
	}
	if cancel, ok := effect.operation.(*childCancellation); ok {
		child, err := t.child(parent, cancel.Child)
		if err != nil {
			return err
		}
		if !child.terminal.Valid() {
			return ErrInvalidChildControl
		}
		return nil
	}
	return ErrInvalidEffect
}

func (t *treeState) start(started Started, lsn LSN) error {
	parentID, child := started.Process.Parent()
	if !child {
		t.rootProcess = newProcessState(started)
	} else {
		parent, err := t.process(parentID)
		if err != nil {
			return err
		}
		spec := started.childSpec()
		debit, err := t.admitChild(parent, spec)
		if err != nil {
			return err
		}
		if !parent.authorizesChild(spec) {
			return ErrInvalidChildStart
		}
		if err := parent.adopt(newProcessState(started), debit, lsn); err != nil {
			return err
		}
		t.unsettledChild = started.Process
	}
	t.startedProcesses++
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
	if parentID, child := exited.Process.Parent(); child {
		parent := t.lookup(parentID)
		parent.inbox = append(parent.inbox, Exit{Child: exited.Process, Termination: p.terminal})
		parent.yielded = false
	}
	p.exitedAt = exited.At
	close(p.done)
	return nil
}

func (t *treeState) reap(reaped Reaped) error {
	child, err := t.process(reaped.Process)
	if err != nil || !child.exited() {
		return ErrInvalidLog
	}
	parentID, ok := reaped.Process.Parent()
	if !ok {
		return ErrInvalidLog
	}
	parent := t.lookup(parentID)
	for _, message := range parent.inbox {
		if exit, ok := message.(Exit); ok && exit.Child == reaped.Process && !parent.terminal.Valid() {
			return ErrInvalidLog
		}
	}
	if parent.terminal.Valid() {
		parent.inbox = slices.DeleteFunc(parent.inbox, func(message Message) bool { exit, ok := message.(Exit); return ok && exit.Child == reaped.Process })
	}
	key, _ := reaped.Process.Key()
	parent.reapChild(key, child)
	return nil
}

func (t *treeState) control(control ControlRequested) error {
	p, err := t.process(control.Process)
	if err != nil {
		return err
	}
	if err := p.admitControl(control.Kind); err != nil {
		return err
	}
	switch control.Kind {
	case ControlPause:
		p.paused = true
	case ControlResume:
		p.paused = false
	default:
		t.terminate(control)
	}
	return nil
}

// terminate records the control's intent on the named process and every live
// descendant, unless a stronger intent is already recorded there.
func (t *treeState) terminate(control ControlRequested) {
	for member := range t.lookup(control.Process).subtree {
		if member.exited() {
			continue
		}
		origin := control.Origin
		if member.started.Process != control.Process {
			origin = ControlOriginParent
		}
		cause := control.Kind.terminationCause(origin)
		if member.terminal.accepts(cause) {
			member.terminate(Termination{cause: cause, reason: control.Reason, correlationID: control.CorrelationID})
		}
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
		charge := func(start LSN, descendants uint64, debit allocation) bool {
			// The root Start, activation, and spawning Step precede every child Start.
			if start < 4 || start <= process.spawnLSN || start >= cut || !claim(claimedStarts, start) {
				return false
			}
			if descendants >= uint64(cut-start) || descendants > 0 && depth+1 == t.limits.MaxDepth || !resourceQuantitiesFit(uint64(cut)-1, t.startedProcesses, 1, descendants) {
				return false
			}
			t.startedProcesses += 1 + descendants
			var ok bool
			process.allocated, ok = process.allocated.add(debit)
			return ok
		}
		for _, child := range process.children {
			debit, err := process.childDebit(child.started.childSpec())
			if err != nil || !charge(child.spawnLSN, 0, debit) {
				return ErrInvalidLog
			}
		}
		for _, child := range process.reaped {
			debit, ok := process.started.Budget.allocation(child.Budget)
			if !ok || !charge(child.SpawnLSN, child.Descendants, debit) {
				return ErrInvalidLog
			}
		}
		if !process.started.Budget.covers(process.usage, process.allocated) || !t.limits.admitsChildren(children, process.activeChildren()) || process.admitMessages(t.limits, 0, nil, 0) != nil {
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
	for _, message := range process.inbox {
		if exit, ok := message.(Exit); ok {
			child := t.lookup(exit.Child)
			if child == nil || !child.exited() || !exit.Termination.equal(child.terminal) {
				return false
			}
			exits++
		}
	}
	return exits == uint64(len(process.children))-process.activeChildren()
}

func orderedProcesses(members iter.Seq[*processState]) []*processState {
	return slices.SortedFunc(members, func(a, b *processState) int { return a.started.Process.compare(b.started.Process) })
}

func (t *treeState) checkpoint() (Checkpoint, error) {
	var value Checkpoint
	for _, p := range orderedProcesses(t.rootProcess.subtree) {
		process, err := p.checkpoint()
		if err != nil {
			return Checkpoint{}, err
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

// validateBoundary rejects a cut inside one batch: a child start without its
// settlement.
func (t *treeState) validateBoundary() error {
	if t.unsettledChild.Valid() {
		return ErrInvalidLog
	}
	return nil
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
	if err := t.validateBoundary(); err != nil {
		return nil, err
	}
	return t, nil
}

// advanceSnapshot folds a complete Store.Read tail. A view must never
// publish the middle of an atomic batch, even if an invalid tail ends there.
func (t *treeState) advanceSnapshot(entries []Entry) error {
	for _, entry := range entries {
		if err := entry.admitAfter(t.epoch, t.limits); err != nil {
			return err
		}
		if _, err := t.apply(entry); err != nil {
			return err
		}
	}
	return t.validateBoundary()
}

func (t *treeState) inspect() TreeInspection {
	view := TreeInspection{Root: t.root, Head: t.head, Epoch: t.epoch}
	for _, p := range orderedProcesses(t.rootProcess.subtree) {
		view.Processes = append(view.Processes, p.inspect(t.epoch))
	}
	return view
}

// admitChild applies the live half of child admission on top of the grant the
// parent can make, and returns that grant for the parent to debit.
func (t *treeState) admitChild(parent *processState, spec ChildSpec) (allocation, error) {
	if parent.terminal.Valid() {
		return allocation{}, ErrInvalidChildStart
	}
	debit, err := parent.childDebit(spec)
	if err != nil {
		return allocation{}, err
	}
	child, err := parent.started.Process.Child(spec.Key)
	if err != nil {
		return allocation{}, err
	}
	if parent.adopted(spec.Key) {
		return allocation{}, ErrInvalidChildStart
	}
	if t.startedProcesses == math.MaxUint64 {
		return allocation{}, ErrCounterExhausted
	}
	active := parent.activeChildren()
	if !t.limits.admitsDepth(child.Depth()) || !t.limits.admitsChildren(parent.startedChildren()+1, active+1) || !t.limits.admitsTreeSize(t.startedProcesses+1) {
		return allocation{}, ErrResourceLimitExceeded
	}
	if !parent.started.Budget.canAllocate(parent.usage, parent.allocated, spec.Budget) || !parent.started.Budget.Messages.Allows(parent.usage.AcceptedMessages, parent.allocated.Messages, debit.Messages, active+parent.effectReservations(nil)) {
		return allocation{}, ErrResourceLimitExceeded
	}
	return debit, nil
}
