package run

import (
	"context"
	"errors"
	"math"
	"slices"
	"sync"
)

const commandCapacity = 32
const resultCapacity = 32

// Reasons for the controls the runtime originates rather than a Host.
const (
	reasonContextCanceled         = "execution context canceled"
	reasonContextDeadlineExceeded = "execution context deadline exceeded"
)

type treeWriter struct {
	runtime         *Runtime
	state           *treeState
	host            context.Context
	ctx             context.Context
	cancel          context.CancelFunc
	mu              sync.RWMutex
	commands        chan commandRequest
	results         chan jobResult
	events          treeEvents
	done            chan struct{}
	stopRequested   chan struct{}
	stopOnce        sync.Once
	readyHead       *processState
	readyTail       *processState
	deferredTail    *processState
	jobs            map[EffectID]*dispatchJob
	steps           map[*processState]context.CancelFunc
	childStarts     []*childStart
	preparing       *childPreparation
	group           commitGroup
	stopping        bool
	failure         error
	checkpointAfter uint64
	// All readers of one committed head share a single wakeup. The writer
	// needs no notification state until the first reader subscribes.
	committed chan struct{}
}

func newTreeWriter(ctx context.Context, runtime *Runtime, state *treeState) *treeWriter {
	work, cancel := context.WithCancelCause(ctx)
	stopRequested := make(chan struct{})
	return &treeWriter{
		runtime:       runtime,
		state:         state,
		host:          ctx,
		ctx:           work,
		cancel:        func() { cancel(ErrWriterStopped) },
		commands:      make(chan commandRequest, commandCapacity),
		results:       make(chan jobResult, resultCapacity),
		events:        treeEvents{host: ctx.Done(), stop: stopRequested},
		done:          make(chan struct{}),
		stopRequested: stopRequested,
		jobs:          make(map[EffectID]*dispatchJob),
		steps:         make(map[*processState]context.CancelFunc),
	}
}

func (t *treeWriter) handle(p *processState) *Handle[Payload] {
	return &Handle[Payload]{runtime: t.runtime, writer: t, process: p, id: p.started.Process, program: p.started.Program, epoch: t.state.epoch}
}

func (t *treeWriter) stop() { t.stopOnce.Do(func() { close(t.stopRequested); t.cancel() }) }

// stoppedError answers a request the stopped writer can no longer serve. A
// tree that stopped because its root exited reports the same
// ErrProcessFinished its live writer gave, so the answer never depends on
// whether the writer had already returned.
func (t *treeWriter) stoppedError() error {
	t.mu.RLock()
	cause := t.failure
	root := t.state.rootProcess
	exited := root != nil && root.exited()
	t.mu.RUnlock()
	if cause == nil && exited {
		return ErrProcessFinished
	}
	if cause == nil {
		cause = ErrClosed
	}
	return t.interrupted(cause)
}

func (t *treeWriter) interrupted(cause error) error {
	t.mu.RLock()
	defer t.mu.RUnlock()
	var ids []EffectID
	for p := range t.state.rootProcess.subtree {
		for pos := range p.pending {
			ids = append(ids, pos.ID(p.started.Process))
		}
	}
	slices.SortFunc(ids, EffectID.Compare)
	return &WriterError{root: t.state.root, epoch: t.state.epoch, head: t.state.head, pending: ids, cause: cause}
}

// record appends what the owner itself decided.
func (t *treeWriter) record(ctx context.Context, records ...Record) error {
	frozen, err := t.state.limits.freezeAll(records)
	if err != nil {
		return err
	}
	return t.append(ctx, frozen)
}

// append keeps admission order: records staged before these commit first.
func (t *treeWriter) append(ctx context.Context, records []frozenRecord) error {
	if err := t.flush(); err != nil {
		return err
	}
	return t.commit(ctx, records)
}

// flush makes the staged group durable, then starts the work its Steps
// declared. Starting work can append, so the group is taken first.
func (t *treeWriter) flush() error {
	group := t.group
	t.group = commitGroup{}
	if err := t.commit(t.ctx, group.records); err != nil {
		return err
	}
	for _, step := range group.steps {
		if err := t.begin(step); err != nil {
			return err
		}
	}
	return nil
}

// commit is the writer's only append. A writer that failed no longer knows
// what the log holds, so it appends nothing more.
func (t *treeWriter) commit(ctx context.Context, records []frozenRecord) error {
	if len(records) == 0 {
		return nil
	}
	if t.failure != nil {
		return t.failure
	}
	batch, err := newBatch(t.state.root, t.state.epoch, t.state.head, records)
	if err != nil {
		return err
	}
	commitCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), t.runtime.storeTimeout)
	defer cancel()
	if err := invokeCallbackErr("Store.Append", func() error { return t.runtime.store.Append(commitCtx, batch) }); err != nil {
		return err
	}
	t.applyCommitted(batch)
	for _, entry := range batch.entries {
		t.wake(entry.Record)
	}
	return nil
}

// Schedule from committed changes. Only a termination interrupts work in
// a live tree. Rejected controls settle the caller's Effect alone.
func (t *treeWriter) wake(record Record) {
	id := record.process()
	switch record.(type) {
	case Started, Activated, Checkpoint:
		return
	case Exited:
		parent, ok := id.Parent()
		if ok {
			t.enqueue(t.state.lookup(parent))
		}
		return
	}
	p := t.state.lookup(id)
	switch change := record.(type) {
	case ChildCanceled:
		t.enqueue(t.state.lookup(change.EffectID().Process))
		t.stopSubtree(p)
		return
	case Stepped, ExecutionFailed, ControlRequested:
		if p.terminal.Valid() {
			t.stopSubtree(p)
			return
		}
	}
	t.enqueue(p)
}

func (t *treeWriter) stopSubtree(p *processState) {
	// Any member of the deferred prefix may now be terminal.
	t.deferredTail = nil
	for _, member := range p.orderedSubtree() {
		t.cancelWork(member)
		t.enqueue(member)
	}
}

func (t *treeWriter) applyCommitted(batch Batch) {
	t.mu.Lock()
	defer t.mu.Unlock()
	for _, entry := range batch.entries {
		t.state.apply(entry.Entry)
	}
	t.wakeReaders()
}

func (t *treeWriter) nextCommit() <-chan struct{} {
	if t == nil {
		return nil
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.committed == nil {
		select {
		case <-t.done:
			return nil
		default:
			t.committed = make(chan struct{})
		}
	}
	return t.committed
}

func (t *treeWriter) wakeReaders() {
	if t.committed != nil {
		close(t.committed)
		t.committed = nil
	}
}

// Closing the writer and notifying readers share the subscription lock so
// no reader can subscribe after the last wakeup.
func (t *treeWriter) release() {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.wakeReaders()
	close(t.done)
}

// Only the writer links processes. A process exits when selected here or with
// its own last Step, never while linked, so the links survive every wake.
func (t *treeWriter) enqueue(p *processState) {
	if p.nextReady != nil || t.readyTail == p || p.exited() || t.steps[p] != nil {
		return
	}
	if !p.ready() && !p.terminal.Valid() {
		return
	}
	if t.readyTail == nil {
		t.readyHead = p
	} else {
		t.readyTail.nextReady = p
	}
	t.readyTail = p
}

// A due checkpoint blocks new Steps while allowing terminal processes
// to drain. Leave the deferred prefix in FIFO order and resume the scan
// at its end, even when new work arrives behind it.
func (t *treeWriter) dequeue() *processState {
	p := t.readyHead
	var prev *processState
	if t.checkpointDue() {
		prev = t.deferredTail
		if prev != nil {
			p = prev.nextReady
		}
		for p != nil && !p.terminal.Valid() {
			prev, p = p, p.nextReady
		}
		t.deferredTail = prev
	} else if t.deferredTail != nil {
		t.deferredTail = nil
	}
	if p == nil {
		return nil
	}
	if prev == nil {
		t.readyHead = p.nextReady
	} else {
		prev.nextReady = p.nextReady
	}
	if t.readyTail == p {
		t.readyTail = prev
	}
	p.nextReady = nil
	return p
}

// run is the tree's single owner goroutine. It first resumes the Effects its
// log left pending, which a newly started tree has none of. Pending events are
// served before new Steps so commands, results and stop requests are never
// starved by ready work; it returns once no owned work remains and the tree is
// halted or done.
func (t *treeWriter) run() {
	defer t.release()
	defer t.cancel()
	t.failOn(t.activate())
	for !t.finished() {
		if t.accepting() && (t.servePending() || t.advanceNext()) {
			continue
		}
		t.awaitEvent()
	}
}

// treeEvents are the owner's one-shot inputs; each is cleared once handled.
type treeEvents struct {
	host <-chan struct{}
	stop <-chan struct{}
}

func (t *treeWriter) accepting() bool { return !t.stopping && t.failure == nil }

func (t *treeWriter) idle() bool {
	return len(t.jobs) == 0 && len(t.steps) == 0 && t.preparing == nil
}

func (t *treeWriter) finished() bool {
	if !t.idle() {
		return false
	}
	return !t.accepting() || t.state.rootProcess.exited()
}

func (t *treeWriter) servePending() bool {
	select {
	case <-t.events.stop:
		t.handleStop()
		return true
	default:
	}
	select {
	case <-t.events.host:
		t.failOn(t.recordHostCancellation())
		return true
	default:
	}
	// An always-busy mailbox must not postpone a quiescent snapshot forever.
	if t.checkpointDue() && len(t.steps) == 0 {
		t.failOn(t.checkpoint())
		return true
	}
	select {
	case command := <-t.commands:
		t.handleCommand(command)
	case result := <-t.results:
		t.handleResults(result)
	default:
		return false
	}
	return true
}

func (t *treeWriter) awaitEvent() {
	select {
	case command := <-t.commands:
		t.handleCommand(command)
	case result := <-t.results:
		t.handleResults(result)
	case <-t.events.stop:
		t.handleStop()
	case <-t.events.host:
		t.failOn(t.recordHostCancellation())
	}
}

// recordHostCancellation records the Host's cancellation, once, as a control of the root.
// Closing a local writer cancels its workers, not the durable computation.
func (t *treeWriter) recordHostCancellation() error {
	canceled := t.host.Err()
	if t.events.host == nil || canceled == nil {
		return nil
	}
	t.events.host = nil
	if !t.accepting() || t.state.rootProcess.exited() {
		return nil
	}
	control := ControlRequested{Process: t.state.root, Kind: ControlKindCancel, Reason: reasonContextCanceled, At: recordedNow()}
	if errors.Is(canceled, context.DeadlineExceeded) {
		control.Kind, control.Reason = ControlKindDeadline, reasonContextDeadlineExceeded
	}
	return t.record(t.ctx, control)
}

func (t *treeWriter) advanceNext() bool {
	p := t.dequeue()
	if p == nil {
		return false
	}
	t.failOn(t.advance(p))
	return true
}

// A Host cancellation that came first ends the computation, so stopping this
// writer must not leave it unrecorded.
func (t *treeWriter) handleStop() {
	t.events.stop = nil
	t.failOn(t.recordHostCancellation())
	t.stopping = true
	t.cancel()
}

func (t *treeWriter) failOn(err error) {
	if err != nil {
		t.fail(err)
	}
}

func (t *treeWriter) fail(err error) {
	t.mu.Lock()
	if t.failure == nil {
		t.failure = err
	}
	t.mu.Unlock()
	t.cancel()
}

func (t *treeWriter) advance(p *processState) error {
	if p.terminal.Valid() {
		return t.exit(p)
	}
	// A Host may pause the process after it was queued.
	if p.paused {
		return nil
	}
	if p.progress.CommittedSteps == math.MaxUint64 {
		failure, _ := StepFailure(ErrCounterExhausted)
		return t.reject(p, failure)
	}
	turn := Turn{Process: p.started.Process, Step: p.progress.CommittedSteps + 1, Messages: p.inbox()}
	ctx, cancel := context.WithCancel(t.ctx)
	t.steps[p] = cancel
	program, execution, limits := p.program, p.execution, t.state.limits
	go func() {
		step, operands, failure := proposeStep(pureContext{Context: ctx}, program, execution, turn, limits)
		t.results <- stepResult{process: p, step: step, operands: operands, failure: failure}
	}()
	return nil
}

// proposeStep runs one Step and settles everything about its record that needs
// no tree state, which leaves the owner only the state to admit it against.
func proposeStep(ctx context.Context, program Program[Payload, Payload], execution Execution, turn Turn, limits TreeLimits) (frozenRecord, effectOperands, Failure) {
	transition, operands, err := stepExecution(ctx, execution, turn)
	if err != nil {
		return frozenRecord{}, nil, stepFailure(err, failureExecutionStepFailed)
	}
	step := Stepped{Process: turn.Process, Step: turn.Step, Delivered: uint32(turn.Messages.Len()), Transition: transition, At: recordedNow()}
	var frozen frozenRecord
	if step, err = step.conform(program.descriptor); err == nil {
		frozen, err = limits.freeze(step)
	}
	if err != nil {
		return frozenRecord{}, nil, stepFailure(err, transitionClassification(err))
	}
	return frozen, operands, Failure{}
}

// stepFailure records err as it classifies itself, or under fallback.
func stepFailure(err error, fallback FailureClassification) Failure {
	if failure, classified := StepFailure(err); classified {
		return failure
	}
	return fallback.causedBy(err)
}

// handleResults settles result together with the results already waiting behind
// it, so Processes that finish work at the same time share one append. Later
// arrivals form the next group, which keeps commands and stop requests served.
func (t *treeWriter) handleResults(result jobResult) {
	for waiting := len(t.results); ; waiting-- {
		switch value := result.(type) {
		case dispatchResult:
			t.handleDispatch(value)
		case stepResult:
			t.handleStep(value)
		case childResult:
			t.failOn(t.flush())
			t.handleChild(value)
		}
		if waiting == 0 {
			break
		}
		result = <-t.results
	}
	t.failOn(t.flush())
}

// commitGroup holds what results that arrived together settle. A member never
// ends another Process, so each is admitted as if it committed alone. A Step
// that ends live descendants commits after the group; one that cancels a child
// closes it, because the child's own Step may be the next result.
type commitGroup struct {
	records []frozenRecord
	steps   []admittedStep
}

// admittedStep starts its Effects once its record is durable.
type admittedStep struct {
	process  *processState
	stepped  Stepped
	operands effectOperands
}

func (t *treeWriter) handleStep(result stepResult) {
	p := result.process
	cancel := t.steps[p]
	delete(t.steps, p)
	cancel()
	if !t.accepting() {
		return
	}
	if p.terminal.Valid() {
		t.enqueue(p)
		return
	}
	if result.failure.Valid() {
		// A Step that failed once its context ended says nothing of its own.
		if t.ctx.Err() != nil {
			t.failOn(t.recordHostCancellation())
			return
		}
		t.failOn(t.reject(p, result.failure))
		return
	}
	t.failOn(t.commitStep(result))
}

func (t *treeWriter) commitStep(result stepResult) error {
	p, step := result.process, result.step.record.(Stepped)
	if err := p.admitStep(step, t.state.limits); err != nil {
		return t.reject(p, stepFailure(err, transitionClassification(err)))
	}
	termination, ends := step.Transition.termination()
	switch {
	case !ends:
		t.group.records = append(t.group.records, result.step)
		t.group.steps = append(t.group.steps, admittedStep{process: p, stepped: step, operands: result.operands})
		if step.Transition.cancelsChild() {
			return t.flush()
		}
		return nil
	case t.readyToExit(p):
		exited, err := t.state.limits.freeze(Exited{Process: p.started.Process, Termination: termination, At: recordedNow()})
		if err != nil {
			return err
		}
		t.group.records = append(t.group.records, result.step, exited)
		return nil
	default:
		return t.append(t.ctx, []frozenRecord{result.step})
	}
}

func (t *treeWriter) begin(step admittedStep) error {
	t.mu.Lock()
	step.process.supply(step.operands)
	t.mu.Unlock()
	for intent := range step.stepped.Intents() {
		if err := t.perform(step.process, intent); err != nil {
			return err
		}
	}
	if !t.checkpointDue() {
		t.checkpointAfter++
	}
	return nil
}

// transitionClassification names what an inadmissible Transition violated.
func transitionClassification(err error) FailureClassification {
	switch {
	case errors.Is(err, ErrInvalidCapability):
		return failureRuntimeCapabilityDenied
	case errors.Is(err, ErrInvalidEffect):
		return failureExecutionEffectInvalid
	default:
		return failureExecutionTransitionInvalid
	}
}

func (t *treeWriter) reject(p *processState, failure Failure) error {
	return t.record(t.ctx, ExecutionFailed{Process: p.started.Process, Failure: failure, At: recordedNow()})
}

func (t *treeWriter) exit(p *processState) error {
	if !t.readyToExit(p) {
		return nil
	}
	return t.record(t.ctx, Exited{Process: p.started.Process, Termination: p.terminal, At: recordedNow()})
}

// A replay can still resolve an Unknown. Only this process's pending
// identities can block its Exit, regardless of work in the rest of the tree.
func (t *treeWriter) readyToExit(p *processState) bool {
	if !p.drained() {
		return false
	}
	for pos := range p.pending {
		if t.jobs[pos.ID(p.started.Process)] != nil {
			return false
		}
	}
	return true
}

func (t *treeWriter) cancelWork(p *processState) {
	if t.preparing != nil && t.preparing.parent == p {
		t.preparing.cancel()
	}
	if cancel := t.steps[p]; cancel != nil {
		cancel()
	}
	for pos := range p.pending {
		if job := t.jobs[pos.ID(p.started.Process)]; job != nil {
			job.cancel()
		}
	}
}

func (t *treeWriter) checkpointDue() bool {
	return t.checkpointAfter >= t.runtime.checkpointInterval
}

func (t *treeWriter) checkpoint() error {
	checkpoint, err := t.state.checkpoint()
	if failed, ok := errors.AsType[*snapshotError](err); ok {
		// The checkpoint stays due and follows once this process has ended.
		return t.reject(failed.process, failureRuntimeProcessSnapshotFailed.causedBy(failed.cause))
	}
	if err != nil {
		return err
	}
	if err := t.record(t.ctx, checkpoint); err != nil {
		return err
	}
	t.checkpointAfter = 0
	return nil
}

// Queue every member before resuming work. A framework effect can wake
// another member immediately, but must not move it ahead of its siblings.
func (t *treeWriter) activate() error {
	members := t.state.rootProcess.orderedSubtree()
	for _, p := range members {
		t.enqueue(p)
	}
	var work []EffectPosition
	for _, p := range members {
		work = work[:0]
		for pos, pending := range p.pending {
			if !pending.unknown().Valid() {
				work = append(work, pos)
			}
		}
		slices.SortFunc(work, EffectPosition.Compare)
		for _, pos := range work {
			intent := EffectIntent{ID: pos.ID(p.started.Process), Effect: p.pending[pos].effect}
			if err := t.resumeEffect(p, intent); err != nil {
				return err
			}
		}
	}
	return nil
}

// resumeEffect cancels a child start its finished parent no longer wants,
// settles Unknown an Effect that may not repeat, and redispatches the rest.
func (t *treeWriter) resumeEffect(p *processState, intent EffectIntent) error {
	switch {
	case intent.Effect.Target() == EffectTargetFramework && p.terminal.Valid():
		return t.rejectChild(intent.ID, failureRuntimeChildRequestCanceled.causedBy(ErrProcessFinished))
	case !intent.Effect.permitsReplay() || p.terminal.Valid():
		failure := failureRuntimeEffectRecoveryInvalid.causedBy(ErrEffectOutcomeUnknown)
		return t.record(t.ctx, EffectSettled{ID: intent.ID, Outcome: interruptedSettlement(failure), At: recordedNow()})
	default:
		return t.perform(p, intent)
	}
}

func (t *treeWriter) dispatch(p *processState, intent EffectIntent, reply chan commandResponse) {
	id := intent.ID
	ctx, cancel := context.WithCancel(t.ctx)
	request := EffectRequest{id: id, epoch: t.state.epoch, program: p.started.Program, effect: intent.Effect, operand: p.pending[id.Position()].operand}
	job := &dispatchJob{cancel: cancel, reply: reply}
	t.jobs[id] = job
	dispatcher, middlewares := p.program.dispatcher, t.runtime.dispatchMiddlewares
	emit, limits := t.emitter(p, id), t.state.limits
	go func() {
		outcome, err := invokeCallback("Dispatcher.Dispatch", func() (Settlement, error) {
			return decorate(dispatcher, middlewares).Dispatch(ctx, request, emit)
		})
		if err != nil {
			outcome = interruptedSettlement(failureRuntimeDispatchFailed.causedBy(err))
		} else if !outcome.Valid() {
			outcome = interruptedSettlement(failureRuntimeDispatchSettlementInvalid.causedBy(ErrInvalidSettlement))
		}
		settled := EffectSettled{ID: id, Outcome: outcome, At: recordedNow()}
		frozen, err := limits.freeze(settled)
		if err != nil {
			// The work happened even though the log cannot hold its outcome.
			settled.Outcome = interruptedSettlement(failureRuntimeDispatchSettlementInvalid.causedBy(err))
			frozen, err = limits.freeze(settled)
		}
		t.results <- dispatchResult{effect: id, settled: frozen, err: err}
	}()
}

func (t *treeWriter) handleDispatch(result dispatchResult) {
	job := t.jobs[result.effect]
	delete(t.jobs, result.effect)
	job.cancel()
	switch {
	case job.reply != nil:
		job.reply <- commandResponse{err: t.commitReplay(result)}
	case result.err != nil:
		t.fail(result.err)
	default:
		t.group.records = append(t.group.records, result.settled)
	}
}

// commitReplay commits the settlement a Host asked for and waits on.
func (t *treeWriter) commitReplay(result dispatchResult) error {
	if result.err != nil {
		t.fail(result.err)
		return result.err
	}
	outcome := result.settled.record.(EffectSettled).Outcome
	process := t.state.lookup(result.effect.Process)
	if err := process.validateResolution(process.pending[result.effect.Position()], outcome); err != nil {
		// A terminating process may have been waiting for this job to finish.
		t.enqueue(process)
		return err
	}
	if err := t.append(t.ctx, []frozenRecord{result.settled}); err != nil {
		t.fail(err)
		return err
	}
	if outcome.Status() == SettlementStatusUnknown {
		return ErrEffectOutcomeUnknown
	}
	return nil
}

// A live Step and recovery both supply the committed declaration. Only
// external calls can leave a job the Host may later replay.
func (t *treeWriter) perform(p *processState, intent EffectIntent) error {
	switch operation := intent.Effect.operation.(type) {
	case *dispatcherCall:
		t.dispatch(p, intent, nil)
		return nil
	case *ChildSpec:
		child, err := intent.ID.Process.Child(operation.Key)
		if err != nil {
			return err
		}
		t.childStarts = append(t.childStarts, &childStart{parent: p, id: intent.ID, process: child, spec: operation})
		return t.startNextChild()
	case *childCancellation:
		return t.control(p, intent, operation.Child, func(*processState) ([]Record, error) {
			return []Record{ChildCanceled{Process: operation.Child, Position: intent.ID.Position(), At: recordedNow()}}, nil
		})
	case *childSignal:
		return t.control(p, intent, operation.Child, func(child *processState) ([]Record, error) {
			records, err := signalCommand(signalBatch{operation.Signal}.unadmitted).records(t, child)
			if err != nil {
				return nil, err
			}
			return append(records, EffectSettled{ID: intent.ID, Outcome: appliedSettlement(), At: recordedNow()}), nil
		})
	default:
		return ErrInvalidEffect
	}
}

// control acts on a child this parent started. The parent can name a child
// before its start settles, so a control declared after that start waits for it.
func (t *treeWriter) control(p *processState, intent EffectIntent, id ProcessID, act func(*processState) ([]Record, error)) error {
	child, err := p.child(id)
	if err != nil {
		if start := t.unsettledStart(id); start != nil && start.parent == p {
			start.controls = append(start.controls, intent)
			return nil
		}
	} else {
		var records []Record
		if records, err = act(child); err == nil {
			return t.record(t.ctx, records...)
		}
	}
	return t.rejectChild(intent.ID, failureRuntimeChildRequestInvalid.causedBy(err))
}

func (t *treeWriter) unsettledStart(child ProcessID) *childStart {
	if t.preparing != nil && t.preparing.process == child {
		return t.preparing.childStart
	}
	for _, start := range t.childStarts {
		if start.process == child {
			return start
		}
	}
	return nil
}

// performControls performs the controls that waited for start, now that its child
// either exists or never will.
func (t *treeWriter) performControls(start *childStart) error {
	for _, control := range start.controls {
		if err := t.resumeEffect(start.parent, control); err != nil {
			return err
		}
	}
	return nil
}

// Preparing one child at a time avoids a second authority for grants and paths.
// The actor still handles controls and inbox admissions while callbacks run.
func (t *treeWriter) startNextChild() error {
	if t.preparing != nil {
		return nil
	}
	for len(t.childStarts) > 0 {
		start := t.childStarts[0]
		t.childStarts[0] = nil
		t.childStarts = t.childStarts[1:]
		if rejection := t.admitStart(start); rejection.Valid() {
			if err := t.rejectChild(start.id, rejection); err != nil {
				return err
			}
			if err := t.performControls(start); err != nil {
				return err
			}
			continue
		}
		ctx, cancel := context.WithCancel(t.ctx)
		t.preparing = &childPreparation{childStart: start, cancel: cancel}
		program := start.parent.program
		go func() { t.results <- t.prepareChild(ctx, start.process, program, start.spec) }()
		return nil
	}
	t.childStarts = nil
	return nil
}

func (t *treeWriter) admitStart(start *childStart) Failure {
	if start.parent.terminal.Valid() {
		return failureRuntimeChildRequestCanceled.causedBy(ErrProcessFinished)
	}
	if err := t.state.admitChild(start.parent, *start.spec); err != nil {
		return failureRuntimeChildRequestInvalid.causedBy(err)
	}
	return Failure{}
}

func (t *treeWriter) prepareChild(ctx context.Context, child ProcessID, parent Program[Payload, Payload], spec *ChildSpec) childResult {
	rejected := func(err error, classification FailureClassification) childResult {
		return childResult{failure: classification.causedBy(err)}
	}
	program, err := t.runtime.resolve(parent, spec.Program)
	if err != nil {
		return rejected(err, failureRuntimeChildRequestInvalid)
	}
	input, err := program.descriptor.AdmitInput(spec.Input)
	if err != nil {
		return rejected(err, failureRuntimeChildRequestInvalid)
	}
	admission := ProcessAdmission{process: child, program: program.Ref(), descriptor: program.descriptor, budget: spec.Budget, capabilities: spec.Capabilities}
	if admissionErr := admitProcess(ctx, t.runtime.admitter, admission); admissionErr != nil {
		return rejected(admissionErr, failureRuntimeChildAdmissionRejected)
	}
	if canceled := ctx.Err(); canceled != nil {
		return rejected(canceled, failureRuntimeChildRequestCanceled)
	}
	execution, err := startExecution(program.definition, input)
	if err != nil {
		return rejected(err, failureRuntimeProcessStartFailed)
	}
	return childResult{program: program, execution: execution}
}

func (t *treeWriter) handleChild(result childResult) {
	start := t.preparing
	start.cancel()
	if !t.accepting() {
		t.preparing = nil
		return
	}
	err := t.commitChild(result)
	t.preparing = nil
	if err == nil {
		err = t.performControls(start.childStart)
	}
	if err == nil {
		err = t.startNextChild()
	}
	t.failOn(err)
}

func (t *treeWriter) rejectChild(id EffectID, failure Failure) error {
	outcome, err := NewFailedSettlement(failure, Payload{})
	if err != nil {
		return err
	}
	return t.record(t.ctx, EffectSettled{ID: id, Outcome: outcome, At: recordedNow()})
}

func (t *treeWriter) commitChild(result childResult) error {
	start := t.preparing
	// The parent could spend or end while the callbacks ran.
	rejection := t.admitStart(start.childStart)
	if !rejection.Valid() {
		rejection = result.failure
	}
	if rejection.Valid() {
		return t.rejectChild(start.id, rejection)
	}
	spawned := Spawned{Process: start.process, Program: start.spec.Program, Position: start.id.Position(), At: recordedNow()}
	if err := t.record(t.ctx, spawned); err != nil {
		return err
	}
	p := t.state.lookup(start.process)
	p.program, p.execution = result.program, result.execution
	return nil
}

func (t *treeWriter) handleCommand(request commandRequest) {
	p := t.state.lookup(request.process)
	switch {
	case !t.accepting():
		request.reply <- commandResponse{err: ErrClosed}
		return
	case p == nil:
		request.reply <- commandResponse{err: ErrProcessNotFound}
		return
	}
	switch operation := request.command.(type) {
	case quiesceCommand:
		t.quiesce(request, operation)
	case replayCommand:
		t.replay(request, p, operation.position.ID(p.started.Process))
	case recordingCommand:
		records, err := operation.records(t, p)
		if err == nil {
			err = t.commitRequested(request.ctx, records)
		}
		request.reply <- commandResponse{accepted: err == nil && len(records) > 0, err: err}
	default:
		request.reply <- commandResponse{err: ErrInvalidProcessControl}
	}
}

func (t *treeWriter) quiesce(request commandRequest, operation quiesceCommand) {
	if err := request.ctx.Err(); err != nil {
		request.reply <- commandResponse{err: err}
		return
	}
	if operation.head != t.state.head || !t.idle() || t.readyHead != nil {
		request.reply <- commandResponse{}
		return
	}
	pause := controlCommand{kind: ControlKindPause, reason: operation.reason}
	var records []Record
	for _, p := range t.state.rootProcess.orderedSubtree() {
		if p.paused || p.terminal.Valid() {
			continue
		}
		member, err := pause.records(t, p)
		if err != nil {
			request.reply <- commandResponse{err: err}
			return
		}
		records = append(records, member...)
	}
	err := t.commitRequested(request.ctx, records)
	request.reply <- commandResponse{head: t.state.head, err: err}
}

// commitRequested appends a Handle's records. Records the log cannot hold are
// the caller's error; a failed append stops this writer.
func (t *treeWriter) commitRequested(ctx context.Context, records []Record) error {
	frozen, err := t.state.limits.freezeAll(records)
	if err != nil {
		return err
	}
	err = t.append(ctx, frozen)
	t.failOn(err)
	return err
}

// A Host may investigate a settled Unknown only while no replay owns it.
func (t *treeWriter) unresolved(p *processState, id EffectID) (effectState, error) {
	pending, err := p.settleable(id.Position())
	if err != nil {
		return effectState{}, err
	}
	if !pending.unknown().Valid() || t.jobs[id] != nil {
		return effectState{}, ErrEffectNotPending
	}
	return pending, nil
}

// replay redispatches an Unknown Effect that its policy allows to repeat; the
// reply waits for the new settlement.
func (t *treeWriter) replay(request commandRequest, p *processState, id EffectID) {
	pending, err := t.unresolved(p, id)
	switch {
	case err != nil:
		request.reply <- commandResponse{err: err}
	case !pending.effect.permitsReplay() || p.terminal.Valid():
		request.reply <- commandResponse{err: ErrEffectReplayForbidden}
	default:
		t.dispatch(p, EffectIntent{ID: id, Effect: pending.effect}, request.reply)
	}
}

type dispatchJob struct {
	cancel context.CancelFunc
	reply  chan commandResponse
}

type dispatchResult struct {
	effect  EffectID
	settled frozenRecord
	err     error
}

type jobResult interface{ jobResult() }

func (dispatchResult) jobResult() {}

type stepResult struct {
	process  *processState
	step     frozenRecord
	operands effectOperands
	failure  Failure
}

func (stepResult) jobResult() {}

func (t *treeWriter) emitter(p *processState, id EffectID) DeltaEmitter {
	if t.runtime.deltas == nil {
		return discardDelta
	}
	pos := id.Position()
	pending := p.pending[pos]
	if pending.dispatch != nil && pending.dispatch.stream != nil {
		return pending.dispatch.stream.emit
	}
	emitter := &deltaEmitter{effect: id, epoch: t.state.epoch, channel: t.runtime.deltas}
	if pending.effect.permitsReplay() {
		t.mu.Lock()
		p.dispatchState(pos).stream = emitter
		t.mu.Unlock()
	}
	return emitter.emit
}

// childStart is a start that has not settled, with the controls its parent
// has since declared for the same child.
type childStart struct {
	parent   *processState
	id       EffectID
	process  ProcessID
	spec     *ChildSpec
	controls []EffectIntent
}

type childPreparation struct {
	*childStart
	cancel context.CancelFunc
}

// childResult is a child ready to run, or the Failure that rejects its start.
type childResult struct {
	program   Program[Payload, Payload]
	execution Execution
	failure   Failure
}

func (childResult) jobResult() {}
