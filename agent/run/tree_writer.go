package run

import (
	"cmp"
	"context"
	"errors"
	"math"
	"slices"
	"sync"
	"time"
)

const (
	commandCapacity = 32
	resultCapacity  = 32
)

const (
	reasonContextCanceled         = "execution context canceled"
	reasonContextDeadlineExceeded = "execution context deadline exceeded"
	reasonDeadlineReached         = "process deadline reached"
)

// The wall clock can move while a timer counts monotonic time, for example
// across a system sleep, so an alarm is compared with it at least this often.
const clockCheckInterval = time.Minute

// treeWriter owns the state of one process tree. Only its run goroutine commits
// records and changes the state; other goroutines reach it through the channels.
type treeWriter struct {
	runtime *Runtime

	// host is the context of the caller, whose end the log records. ctx is
	// detached from it and carries the steps and the effects.
	host   context.Context
	ctx    context.Context
	cancel context.CancelFunc

	commands     chan commandRequest
	results      chan jobResult
	stopRequests chan error
	done         chan struct{}
	commits      commitSignal

	// Only the run goroutine changes these fields. It holds mu to change what
	// other goroutines read, and they hold mu to read it.
	mu        sync.RWMutex
	state     *treeState
	stopCause error
	failure   error

	// Only the run goroutine uses these fields.
	events               treeEvents
	ready                readyQueue
	jobs                 map[EffectID]*dispatchJob
	steps                map[*processState]context.CancelFunc
	alarms               map[*processState]struct{}
	childStarts          []*childStart
	preparing            *childPreparation
	group                commitGroup
	stepsSinceCheckpoint uint64
}

func newTreeWriter(ctx context.Context, runtime *Runtime, state *treeState) *treeWriter {
	work, cancel := context.WithCancelCause(context.WithoutCancel(ctx))
	stopRequests := make(chan error, 1)
	return &treeWriter{
		runtime:      runtime,
		host:         ctx,
		ctx:          work,
		cancel:       func() { cancel(ErrWriterStopped) },
		commands:     make(chan commandRequest, commandCapacity),
		results:      make(chan jobResult, resultCapacity),
		stopRequests: stopRequests,
		done:         make(chan struct{}),
		state:        state,
		events:       treeEvents{host: ctx.Done(), stop: stopRequests},
		jobs:         make(map[EffectID]*dispatchJob),
		steps:        make(map[*processState]context.CancelFunc),
		alarms:       make(map[*processState]struct{}),
	}
}

func (t *treeWriter) active() bool {
	select {
	case <-t.done:
		return false
	default:
		return !t.rootExited()
	}
}

func (t *treeWriter) epoch() Epoch {
	t.mu.RLock()
	defer t.mu.RUnlock()
	return t.state.epoch
}

func (t *treeWriter) process(id ProcessID) *processState {
	t.mu.RLock()
	defer t.mu.RUnlock()
	return t.state.lookup(id)
}

func (t *treeWriter) rootExited() bool {
	t.mu.RLock()
	defer t.mu.RUnlock()
	return t.state.rootProcess.exited()
}

func (t *treeWriter) stop(cause error) {
	select {
	case t.stopRequests <- cause:
	default:
	}
	t.cancel()
}

func (t *treeWriter) stoppedError() error {
	if t.rootExited() {
		return ErrProcessFinished
	}
	t.mu.RLock()
	cause := cmp.Or(t.failure, t.stopCause)
	t.mu.RUnlock()
	return t.interrupted(cause)
}

func (t *treeWriter) request(ctx context.Context, process ProcessID, operation command) commandResponse {
	request := commandRequest{process: process, command: operation, reply: make(chan commandResponse, 1), ctx: ctx}
	select {
	case t.commands <- request:
	case <-t.done:
		return undecided(t.stoppedError())
	case <-ctx.Done():
		return commandResponse{err: ctx.Err()}
	}
	select {
	case response := <-request.reply:
		return response
	case <-t.done:
		select {
		case response := <-request.reply:
			return response
		default:
			return undecided(t.stoppedError())
		}
	case <-ctx.Done():
		return commandResponse{err: ctx.Err()}
	}
}

func (t *treeWriter) await(ctx context.Context, p *processState) (Result[Payload], error) {
	select {
	case <-p.done:
	case <-t.done:
	case <-ctx.Done():
		return Result[Payload]{}, ctx.Err()
	}
	t.mu.RLock()
	result := p.result()
	t.mu.RUnlock()
	if !result.Valid() {
		return Result[Payload]{}, t.stoppedError()
	}
	return result, nil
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

func (t *treeWriter) record(ctx context.Context, records ...Record) error {
	frozen, err := t.state.limits.freezeAll(records)
	if err != nil {
		return err
	}
	return t.append(ctx, frozen)
}

func (t *treeWriter) append(ctx context.Context, records []frozenRecord) error {
	if err := t.flush(); err != nil {
		return err
	}
	return t.commit(ctx, records)
}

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
	if err := t.runtime.store.append(ctx, batch); err != nil {
		return err
	}
	t.applyCommitted(batch)
	for _, entry := range batch.entries {
		t.wake(entry.Record)
	}
	return nil
}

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
	if p == nil {
		return
	}
	switch change := record.(type) {
	case ChildCanceled:
		t.enqueue(t.state.lookup(change.EffectID().Process))
		t.reconsider(p)
		return
	case ControlRequested:
		t.reconsider(p)
		return
	case Stepped, ExecutionFailed:
		if p.terminal.Valid() {
			t.reconsider(p)
			return
		}
	}
	t.enqueue(p)
}

func (t *treeWriter) reconsider(p *processState) {
	t.ready.reconsider()
	for _, member := range p.orderedSubtree() {
		t.cancelWork(member)
		t.enqueue(member)
	}
}

func (t *treeWriter) applyCommitted(batch Batch) {
	t.mu.Lock()
	for _, entry := range batch.entries {
		t.state.apply(entry.Entry)
	}
	t.mu.Unlock()
	t.commits.notify()
}

func (t *treeWriter) canAdvance(p *processState) bool {
	return !p.exited() && t.steps[p] == nil && (p.ready() || p.terminal.Valid())
}

func (t *treeWriter) enqueue(p *processState) {
	if p.request.Valid() && p.graceEnds.IsZero() {
		p.graceEnds = time.Now().Add(p.program.grace)
	}
	if !t.alarm(p).IsZero() {
		t.alarms[p] = struct{}{}
	}
	if t.canAdvance(p) {
		t.ready.push(p)
	}
}

func (t *treeWriter) alarm(p *processState) time.Time {
	if p.terminal.Valid() {
		return time.Time{}
	}
	at := p.started.Deadline
	if p.request.Valid() {
		at = p.graceEnds
	}
	asleep := p.yielded && !p.held() && t.steps[p] == nil && !t.ready.holds(p)
	if asleep && !p.wakeAt.IsZero() && (at.IsZero() || p.wakeAt.Before(at)) {
		return p.wakeAt
	}
	return at
}

func (t *treeWriter) nextAlarm() (*processState, time.Time) {
	var next *processState
	var earliest time.Time
	for p := range t.alarms {
		switch at := t.alarm(p); {
		case at.IsZero():
			delete(t.alarms, p)
		case next == nil || at.Before(earliest) || at.Equal(earliest) && p.started.Process.compare(next.started.Process) < 0:
			next, earliest = p, at
		}
	}
	return next, earliest
}

func (t *treeWriter) ring() bool {
	p, at := t.nextAlarm()
	now := time.Now()
	if p == nil || now.Before(at) {
		return false
	}
	switch {
	case p.request.Valid() && at.Equal(p.graceEnds):
		t.failOn(t.record(t.ctx, ControlRequested{Process: p.started.Process, Kind: ControlKindExpire, At: recordedTime(now)}))
	case !p.request.Valid() && at.Equal(p.started.Deadline):
		t.failOn(t.record(t.ctx, ControlRequested{Process: p.started.Process, Kind: ControlKindDeadline, Reason: reasonDeadlineReached, At: recordedTime(now)}))
	default:
		t.ready.push(p)
	}
	return true
}

func (t *treeWriter) nextRing() <-chan time.Time {
	p, at := t.nextAlarm()
	if p == nil || !t.accepting() {
		return nil
	}
	return time.After(min(time.Until(at), clockCheckInterval))
}

func (t *treeWriter) next() *processState {
	if t.checkpointDue() {
		return t.ready.popTerminal()
	}
	return t.ready.pop()
}

func (t *treeWriter) run() {
	defer close(t.done)
	defer t.commits.close()
	defer t.cancel()
	t.failOn(t.activate())
	for !t.finished() {
		if t.accepting() && (t.servePending() || t.advanceNext()) {
			continue
		}
		t.awaitEvent()
	}
}

type treeEvents struct {
	host <-chan struct{}
	stop <-chan error
}

func (t *treeWriter) accepting() bool { return t.stopCause == nil && t.failure == nil }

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
	case cause := <-t.events.stop:
		t.handleStop(cause)
		return true
	default:
	}
	select {
	case <-t.events.host:
		t.failOn(t.recordHostCancellation())
		return true
	default:
	}
	if t.ring() {
		return true
	}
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
	case cause := <-t.events.stop:
		t.handleStop(cause)
	case <-t.events.host:
		t.failOn(t.recordHostCancellation())
	case <-t.nextRing():
	}
}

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
	p := t.next()
	if p == nil {
		return false
	}
	t.failOn(t.advance(p))
	return true
}

func (t *treeWriter) handleStop(cause error) {
	t.events.stop = nil
	t.failOn(t.recordHostCancellation())
	t.mu.Lock()
	t.stopCause = cause
	t.mu.Unlock()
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
	if p.held() {
		return nil
	}
	at := recordedNow()
	if !p.canStep(at) {
		t.enqueue(p)
		return nil
	}
	if p.progress.CommittedSteps == math.MaxUint64 {
		return t.reject(p, ErrCounterExhausted.failure)
	}
	turn := Turn{Process: p.started.Process, Step: p.progress.CommittedSteps + 1, At: at, Inbox: p.inbox, RequestedTermination: p.request.Termination}
	ctx, cancel := context.WithCancel(t.ctx)
	t.steps[p] = cancel
	program, execution, limits := p.program, p.execution, t.state.limits
	go func() {
		step, operands, failure := proposeStep(ctx, program, execution, turn, limits)
		t.results <- stepResult{process: p, step: step, operands: operands, failure: failure}
	}()
	return nil
}

func proposeStep(ctx context.Context, program Program[Payload, Payload], execution Execution, turn Turn, limits TreeLimits) (frozenRecord, effectOperands, Failure) {
	transition, operands, err := stepExecution(ctx, execution, turn)
	if err != nil {
		return frozenRecord{}, nil, failureOf(err, failureExecutionStepFailed)
	}
	step := Stepped{
		Process: turn.Process, Step: turn.Step, At: turn.At, Messages: len(turn.Inbox.messages), Signals: len(turn.Inbox.signals),
		Terminating: turn.RequestedTermination.Valid(), Transition: transition,
	}
	var frozen frozenRecord
	if step, err = step.conform(program.descriptor); err == nil {
		frozen, err = limits.freeze(step)
	}
	if err != nil {
		return frozenRecord{}, nil, failureOf(err, ErrInvalidTransition.Classification())
	}
	return frozen, operands, Failure{}
}

func (t *treeWriter) handleResults(first jobResult) {
	alreadyWaiting := len(t.results)
	t.handleResult(first)
	for range alreadyWaiting {
		t.handleResult(<-t.results)
	}
	t.failOn(t.flush())
}

func (t *treeWriter) handleResult(result jobResult) {
	switch value := result.(type) {
	case dispatchResult:
		t.handleDispatch(value)
	case stepResult:
		t.handleStep(value)
	case childResult:
		t.failOn(t.flush())
		t.handleChild(value)
	}
}

type commitGroup struct {
	records []frozenRecord
	steps   []admittedStep
}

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
		if t.ctx.Err() != nil {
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
		return t.reject(p, failureOf(err, ErrInvalidTransition.Classification()))
	}
	termination, ends := p.terminationBy(step.Transition)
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
		t.stepsSinceCheckpoint++
	}
	return nil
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
	if p.terminal.Valid() {
		if t.preparing != nil && t.preparing.parent == p {
			t.preparing.cancel()
		}
		if cancel := t.steps[p]; cancel != nil {
			cancel()
		}
	}
	for pos := range p.pending {
		if job := t.jobs[pos.ID(p.started.Process)]; job != nil && p.withdrawn(pos) {
			job.cancel()
		}
	}
}

func (t *treeWriter) checkpointDue() bool {
	return t.stepsSinceCheckpoint >= t.runtime.config.CheckpointInterval
}

func (t *treeWriter) checkpoint() error {
	checkpoint, err := t.state.checkpoint()
	if failed, ok := errors.AsType[*snapshotError](err); ok {
		return t.reject(failed.process, failureProcessSnapshotFailed.causedBy(failed.cause))
	}
	if err != nil {
		return err
	}
	if err := t.record(t.ctx, checkpoint); err != nil {
		return err
	}
	t.stepsSinceCheckpoint = 0
	return nil
}

func (t *treeWriter) activate() error {
	members := t.state.rootProcess.orderedSubtree()
	for _, p := range members {
		t.enqueue(p)
	}
	var work []EffectPosition
	for _, p := range members {
		work = work[:0]
		for pos, pending := range p.pending {
			if !pending.unknownOutcome().Valid() {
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

func (t *treeWriter) resumeEffect(p *processState, intent EffectIntent) error {
	switch {
	case intent.Effect.Target() == EffectTargetFramework && p.terminal.Valid():
		return t.refuse(intent.ID, failureChildRequestCanceled.causedBy(ErrProcessFinished))
	case intent.Effect.Target() == EffectTargetDispatcher && (!intent.Effect.permitsReplay() || p.withdrawn(intent.ID.Position())):
		return t.record(t.ctx, EffectSettled{ID: intent.ID, Outcome: interruptedSettlement(ErrEffectOutcomeUnknown.failure), At: recordedNow()})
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
	dispatcher, middlewares := p.program.dispatcher, t.runtime.config.DispatchMiddlewares
	emit, limits := t.emitter(p, id), t.state.limits
	go func() {
		outcome, err := invokeCallback("Dispatcher.Dispatch", func() (Settlement, error) {
			return decorate(dispatcher, middlewares).Dispatch(ctx, request, emit)
		})
		if err != nil {
			outcome = interruptedSettlement(failureDispatchFailed.causedBy(err))
		} else if !outcome.Valid() {
			outcome = interruptedSettlement(ErrInvalidSettlement.failure)
		}
		settled := EffectSettled{ID: id, Outcome: outcome, At: recordedNow()}
		frozen, err := limits.freeze(settled)
		if err != nil {
			settled.Outcome = interruptedSettlement(failureOf(err, ErrInvalidSettlement.Classification()))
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
		job.reply <- t.commitReplay(result)
	case result.err != nil:
		t.fail(result.err)
	default:
		t.group.records = append(t.group.records, result.settled)
	}
}

func (t *treeWriter) commitReplay(result dispatchResult) commandResponse {
	if result.err != nil {
		t.fail(result.err)
		return undecided(t.stoppedError())
	}
	outcome := result.settled.record.(EffectSettled).Outcome
	process := t.state.lookup(result.effect.Process)
	if err := process.validateResolution(process.pending[result.effect.Position()], outcome); err != nil {
		t.enqueue(process)
		return commandResponse{err: err}
	}
	response := t.appendRequested(t.ctx, []frozenRecord{result.settled})
	if response.err == nil && outcome.Status() == SettlementStatusUnknown {
		response.err = ErrEffectOutcomeUnknown
	}
	return response
}

func (t *treeWriter) perform(p *processState, intent EffectIntent) error {
	switch operation := intent.Effect.operation.(type) {
	case *dispatcherCall:
		if p.withdrawn(intent.ID.Position()) {
			return t.refuse(intent.ID, failureDispatchCanceled.Failure("the process was asked to terminate before the dispatch"))
		}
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
	return t.refuse(intent.ID, failureOf(err, failureChildRequestInvalid))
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

func (t *treeWriter) performControls(start *childStart) error {
	for _, control := range start.controls {
		if err := t.resumeEffect(start.parent, control); err != nil {
			return err
		}
	}
	return nil
}

func (t *treeWriter) startNextChild() error {
	if t.preparing != nil {
		return nil
	}
	for len(t.childStarts) > 0 {
		start := t.childStarts[0]
		t.childStarts[0] = nil
		t.childStarts = t.childStarts[1:]
		if rejection := t.admitStart(start); rejection.Valid() {
			if err := t.refuse(start.id, rejection); err != nil {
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
		return failureChildRequestCanceled.causedBy(ErrProcessFinished)
	}
	if err := t.state.admitChild(start.parent, *start.spec); err != nil {
		return failureOf(err, failureChildRequestInvalid)
	}
	return Failure{}
}

func (t *treeWriter) prepareChild(ctx context.Context, child ProcessID, parent Program[Payload, Payload], spec *ChildSpec) childResult {
	rejected := func(err error, classification FailureClassification) childResult {
		return childResult{failure: classification.causedBy(err)}
	}
	program, err := parent.resolveChild(spec.Program, t.runtime.config.ProgramResolver)
	if err != nil {
		return rejected(err, failureChildRequestInvalid)
	}
	input, err := program.descriptor.AdmitInput(spec.Input)
	if err != nil {
		return rejected(err, failureChildRequestInvalid)
	}
	admission := ProcessAdmission{started: spec.started(child, recordedNow()), descriptor: program.descriptor}
	if admissionErr := admitProcess(ctx, t.runtime.config.ProcessAdmitter, admission); admissionErr != nil {
		return rejected(admissionErr, failureChildAdmissionRejected)
	}
	if canceled := ctx.Err(); canceled != nil {
		return rejected(canceled, failureChildRequestCanceled)
	}
	execution, err := startExecution(program.definition, input)
	if err != nil {
		return rejected(err, failureProcessStartFailed)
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

func (t *treeWriter) refuse(id EffectID, failure Failure) error {
	outcome, err := NewFailedSettlement(failure, Payload{})
	if err != nil {
		return err
	}
	return t.record(t.ctx, EffectSettled{ID: id, Outcome: outcome, At: recordedNow()})
}

func (t *treeWriter) commitChild(result childResult) error {
	start := t.preparing
	rejection := t.admitStart(start.childStart)
	if !rejection.Valid() {
		rejection = result.failure
	}
	if rejection.Valid() {
		return t.refuse(start.id, rejection)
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
		request.reply <- undecided(t.stoppedError())
		return
	case p == nil:
		request.reply <- undecided(ErrProcessNotActive)
		return
	}
	switch operation := request.command.(type) {
	case quiesceCommand:
		t.quiesce(request, operation)
	case replayCommand:
		t.replay(request, p, operation.position.ID(p.started.Process))
	case recordingCommand:
		records, err := operation.records(t, p)
		if err != nil {
			request.reply <- commandResponse{err: err}
			return
		}
		request.reply <- t.commitRequested(request.ctx, records)
	default:
		request.reply <- commandResponse{err: ErrInvalidProcessControl}
	}
}

func (t *treeWriter) quiesce(request commandRequest, operation quiesceCommand) {
	if err := request.ctx.Err(); err != nil {
		request.reply <- commandResponse{err: err}
		return
	}
	root := t.state.rootProcess
	if operation.head != t.state.head || !t.quiescent() {
		request.reply <- commandResponse{}
		return
	}
	if root.paused {
		request.reply <- commandResponse{accepted: true}
		return
	}
	records, err := controlCommand{kind: ControlKindPause, reason: operation.reason}.records(t, root)
	if err != nil {
		request.reply <- commandResponse{err: err}
		return
	}
	request.reply <- t.commitRequested(request.ctx, records)
}

func (t *treeWriter) quiescent() bool {
	if !t.idle() || !t.ready.empty() {
		return false
	}
	for member := range t.state.rootProcess.subtree {
		if member.request.Valid() {
			return false
		}
	}
	return true
}

func (t *treeWriter) commitRequested(ctx context.Context, records []Record) commandResponse {
	frozen, err := t.state.limits.freezeAll(records)
	if err != nil {
		return commandResponse{err: err}
	}
	return t.appendRequested(ctx, frozen)
}

func (t *treeWriter) appendRequested(ctx context.Context, records []frozenRecord) commandResponse {
	if err := t.append(ctx, records); err != nil {
		t.fail(err)
		return undecided(t.stoppedError())
	}
	return commandResponse{accepted: len(records) > 0}
}

func (t *treeWriter) unknownEffect(p *processState, id EffectID) (effectState, error) {
	pending, err := p.settleable(id.Position())
	if err != nil {
		return effectState{}, err
	}
	if !pending.unknownOutcome().Valid() || t.jobs[id] != nil {
		return effectState{}, ErrEffectNotPending
	}
	return pending, nil
}

func (t *treeWriter) replay(request commandRequest, p *processState, id EffectID) {
	pending, err := t.unknownEffect(p, id)
	switch {
	case err != nil:
		request.reply <- commandResponse{err: err}
	case !pending.effect.permitsReplay() || p.withdrawn(id.Position()):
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
	if t.runtime.config.Deltas == nil {
		return discardDelta
	}
	pos := id.Position()
	pending := p.pending[pos]
	if pending.dispatch != nil && pending.dispatch.stream != nil {
		return pending.dispatch.stream.emit
	}
	emitter := &deltaEmitter{effect: id, epoch: t.state.epoch, channel: t.runtime.config.Deltas}
	if pending.effect.permitsReplay() {
		t.mu.Lock()
		p.dispatchState(pos).stream = emitter
		t.mu.Unlock()
	}
	return emitter.emit
}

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

type childResult struct {
	program   Program[Payload, Payload]
	execution Execution
	failure   Failure
}

func (childResult) jobResult() {}
