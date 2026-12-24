package run

import (
	"context"
	"fmt"
	"maps"
	"math"
	"slices"
	"time"
)

type effectState struct {
	effect   Effect
	operand  any
	dispatch *dispatchState
}

type dispatchState struct {
	unknownOutcome Settlement
	stream         *deltaEmitter
}

func (e effectState) unknownOutcome() Settlement {
	if e.dispatch == nil {
		return Settlement{}
	}
	return e.dispatch.unknownOutcome
}

func (e effectState) checkpoint(pos EffectPosition) EffectCheckpoint {
	return EffectCheckpoint{Position: pos, Effect: e.effect, Outcome: e.unknownOutcome()}
}

type waitBinding struct {
	wait        Wait
	offeredStep uint64
}

type processState struct {
	done           chan struct{}
	nextReady      *processState
	parent         *processState
	started        Started
	inbox          Inbox
	receipts       signalReceipts
	spawnLSN       LSN
	children       map[ChildKey]*processState
	reaped         map[ChildKey]ReapedChild
	waits          map[WaitKey]waitBinding
	pending        map[EffectPosition]effectState
	activeChildren uint64
	progress       ProcessProgress
	granted        Budget
	paused         bool
	yielded        bool
	wakeAt         time.Time
	request        TerminationRequest
	graceEnds      time.Time
	terminal       Termination
	exitedAt       time.Time
	execution      Execution
	program        Program[Payload, Payload]
}

func newProcessState(started Started) *processState {
	return &processState{
		done: make(chan struct{}), started: started,
		granted: Budget{Steps: NewQuota(0), Effects: NewQuota(0), Messages: NewQuota(0)},
	}
}

func (p *processState) start() error {
	execution, err := startExecution(p.program.definition, p.started.Input)
	if err != nil {
		return err
	}
	p.execution = execution
	return nil
}

func (p *processState) restore(ctx context.Context, state ExecutionState) error {
	if p.terminal.Valid() {
		return nil
	}
	if !p.stateful() {
		return p.start()
	}
	execution, err := restoreExecution(ctx, p.program.definition, RestorePoint{Process: p.started.Process, Input: p.started.Input, State: state})
	if err != nil {
		return err
	}
	operands, err := operandsOf(execution, p.intents)
	if err != nil {
		return err
	}
	p.execution = execution
	p.supply(operands)
	return nil
}

func (p *processState) stateful() bool { return !p.terminal.Valid() && p.progress.CommittedSteps != 0 }

func (p *processState) exited() bool { return !p.exitedAt.IsZero() }

func (p *processState) status() Status {
	switch {
	case p.exited():
		return p.terminal.Status()
	case p.terminal.Valid():
		return StatusDraining
	case p.held():
		return StatusPaused
	case p.yielded:
		return StatusWaiting
	default:
		return StatusRunning
	}
}

func (p *processState) ending() bool { return p.request.Valid() || p.terminal.Valid() }

func (p *processState) held() bool {
	for member := p; member != nil && !member.ending(); member = member.parent {
		if member.paused {
			return true
		}
	}
	return false
}

func (p *processState) control(control ControlRequested) {
	switch control.Kind {
	case ControlKindPause:
		p.paused = true
		for member := range p.subtree {
			member.inbox = member.inbox.clone()
		}
	case ControlKindResume:
		p.paused = false
	case ControlKindExpire:
		p.terminate(p.request.Termination)
	default:
		p.requestTermination(control.termination())
	}
}

func (p *processState) admitControl(kind ControlKind) error {
	if p.exited() {
		return ErrProcessFinished
	}
	var accepted bool
	switch kind {
	case ControlKindPause:
		accepted = !p.ending() && !p.paused
	case ControlKindResume:
		if !p.paused && p.held() {
			return fmt.Errorf("%w: the pause belongs to an ancestor", ErrInvalidProcessControl)
		}
		accepted = p.paused
	case ControlKindExpire:
		accepted = p.request.Valid()
	default:
		accepted = kind.Valid()
	}
	if !accepted {
		return fmt.Errorf("%w: a %s process does not admit %s", ErrInvalidProcessControl, p.status(), kind)
	}
	return nil
}

func (p *processState) drained() bool {
	if p.activeChildren != 0 {
		return false
	}
	for _, pending := range p.pending {
		if !pending.unknownOutcome().Valid() {
			return false
		}
	}
	return true
}

func (p *processState) canStep(at time.Time) bool {
	return !p.terminal.Valid() && (!p.yielded || !p.wakeAt.IsZero() && !at.Before(p.wakeAt))
}

func (p *processState) ready() bool { return !p.terminal.Valid() && !p.yielded && !p.held() }

func (p *processState) conformSignal(signal Signal) (Signal, error) {
	var payload Payload
	var err error
	if key := signal.Wait(); !key.Valid() {
		payload, err = p.program.descriptor.AdmitSignal(signal.payload)
	} else if binding, bound := p.waits[key]; bound {
		payload, err = binding.wait.AdmitAnswer(signal.payload)
	} else {
		return signal, nil
	}
	if err != nil {
		return Signal{}, err
	}
	signal.payload = payload
	return signal, nil
}

func (p *processState) admitSignals(signals []Signal, limits TreeLimits) error {
	if p.terminal.Valid() {
		return ErrProcessFinished
	}
	answers := 0
	for _, signal := range signals {
		key := signal.Wait()
		if !key.Valid() {
			continue
		}
		binding, found := p.waits[key]
		if !found || !p.waitPending(binding) {
			return fmt.Errorf("%w: the process offers no wait %q", ErrWaitNotPending, key)
		}
		if _, err := binding.wait.AdmitAnswer(signal.payload); err != nil {
			return err
		}
		answers++
	}
	charge := Usage{AcceptedMessages: uint64(len(signals))}
	return p.admitResources(limits, charge, len(p.inbox.messages)+answers, len(p.inbox.signals)+len(signals)-answers)
}

func (p *processState) admitRecordedSignal(signal Signal, limits TreeLimits) error {
	if err := p.admitSignals([]Signal{signal}, limits); err != nil {
		return err
	}
	return p.receipts.admit(signal.receipt)
}

func (p *processState) accept(signal Signal) {
	p.receipts.add(signal.receipt, 1)
	p.deliver(signal)
}

func (p *processState) deliver(message Message) {
	p.inbox.add(message)
	p.wake()
}

func (p *processState) wake() { p.yielded, p.wakeAt = false, time.Time{} }

func (p *processState) consume(messages []Message) {
	for _, message := range messages {
		switch value := message.(type) {
		case Exit:
			key, _ := value.Child.Key()
			p.reapChild(key)
		case Signal:
			delete(p.waits, value.Wait())
		}
	}
}

func (p *processState) verifyStep(ctx context.Context, stepped Stepped) (effectOperands, error) {
	turn := Turn{Process: stepped.Process, Step: stepped.Step, At: stepped.At, Inbox: p.inbox.prefix(stepped.Messages, stepped.Signals)}
	if stepped.Terminating {
		turn.RequestedTermination = p.request.Termination
	}
	transition, operands, err := stepExecution(ctx, p.execution, turn)
	if ctxErr := ctx.Err(); err != nil && ctxErr != nil {
		return nil, ctxErr
	}
	if err != nil || !transition.equal(stepped.Transition) {
		return nil, fmt.Errorf("%w: process %s step %d", ErrNondeterministicStep, stepped.Process, stepped.Step)
	}
	return operands, nil
}

func (p *processState) advance(stepped Stepped) Inbox {
	p.progress.CommittedSteps = stepped.Step
	transition := stepped.Transition
	consumed, left, _ := p.inbox.split(stepped)
	if termination, ends := p.terminationBy(transition); ends {
		p.terminate(termination)
		return consumed
	}
	p.wake()
	if p.suspends(stepped) {
		p.yielded, p.wakeAt = true, transition.wakeAt
	}
	if stepped.Terminating && p.request.Step == 0 {
		p.request.Step = stepped.Step
	}
	p.consume(consumed.messages)
	p.inbox = left
	if !p.ready() {
		p.inbox = left.clone()
	}
	if len(transition.waits) != 0 && p.waits == nil {
		p.waits = make(map[WaitKey]waitBinding, len(transition.waits))
	}
	for _, wait := range transition.waits {
		p.waits[wait.Key] = waitBinding{wait: wait, offeredStep: stepped.Step}
	}
	for intent := range stepped.Intents() {
		p.prepare(intent.ID.Position(), intent.Effect, Settlement{}, len(transition.effects))
	}
	return consumed
}

func (p *processState) admitFailure() error {
	if p.terminal.Valid() {
		return ErrInvalidLog
	}
	return nil
}

func (p *processState) terminationBy(transition Transition) (Termination, bool) {
	if transition.kind == TransitionKindTerminate {
		return p.request.Termination, true
	}
	return transition.termination()
}

func (p *processState) suspends(step Stepped) bool {
	return step.Transition.kind == TransitionKindYield && step.Terminating == p.request.Valid() &&
		step.Messages == len(p.inbox.messages) && step.Signals == len(p.inbox.signals)
}

func (p *processState) requestTermination(termination Termination) {
	if !p.exited() && p.terminal.accepts(termination.Cause()) && !p.defers(termination) {
		p.terminate(termination)
	}
}

func (p *processState) defers(termination Termination) bool {
	if !p.graceful() || !termination.requestable() {
		return false
	}
	if !p.request.Valid() {
		p.request = TerminationRequest{Termination: termination}
		p.paused = false
		p.wake()
	}
	return true
}

func (p *processState) graceful() bool {
	return p.started.Program.declaration.Graceful && p.stateful()
}

func (p *processState) withdrawn(pos EffectPosition) bool {
	return p.terminal.Valid() || p.request.withdraws(pos)
}

func (p *processState) terminate(termination Termination) {
	p.drain(termination)
	descendant := termination.descendant()
	finished := termination.cause == TerminationCauseInvalid
	unvisited := slices.Collect(maps.Values(p.children))
	for len(unvisited) > 0 {
		last := len(unvisited) - 1
		member := unvisited[last]
		unvisited = unvisited[:last]
		if member.exited() || !member.terminal.accepts(descendant.Cause()) || finished && member.terminal.Valid() || member.defers(descendant) {
			continue
		}
		member.drain(descendant)
		unvisited = slices.AppendSeq(unvisited, maps.Values(member.children))
	}
}

func (p *processState) drain(termination Termination) {
	p.terminal = termination
	p.request = TerminationRequest{}
	p.execution = nil
	p.inbox = Inbox{}
	for pos, pending := range p.pending {
		if pending.dispatch != nil {
			pending.dispatch.stream = nil
		}
		if pending.operand != nil {
			pending.operand = nil
			p.pending[pos] = pending
		}
	}
	for key, child := range p.children {
		if child.exited() {
			p.reapChild(key)
		}
	}
	p.waits = nil
	p.paused = false
	p.wake()
}

func (p *processState) confirmSignal(effect Effect, outcome Settlement) error {
	if effect.startsChild() {
		return ErrInvalidChildStart
	}
	signal, ok := effect.operation.(*childSignal)
	if !ok || p.terminal.Valid() || !outcome.payload.Equal(appliedSettlement().payload) {
		return ErrInvalidChildControl
	}
	child, err := p.child(signal.Child)
	if err != nil {
		return err
	}
	receipt, exists := child.receipts.byID[signal.Signal.ID()]
	if !exists {
		return ErrInvalidChildControl
	}
	if err := receipt.confirm(signal.Signal); err != nil {
		return fmt.Errorf("%w: %w", ErrInvalidChildControl, err)
	}
	return nil
}

func (p *processState) prepare(pos EffectPosition, effect Effect, unknown Settlement, sizeHint int) {
	if p.pending == nil {
		p.pending = make(map[EffectPosition]effectState, sizeHint)
	}
	state := effectState{effect: effect}
	if unknown.Valid() {
		state.dispatch = &dispatchState{unknownOutcome: unknown}
	}
	p.pending[pos] = state
}

func (p *processState) supply(operands effectOperands) {
	for pos, operand := range operands {
		pending := p.pending[pos]
		pending.operand = operand
		p.pending[pos] = pending
	}
}

func (p *processState) dispatchState(pos EffectPosition) *dispatchState {
	pending := p.pending[pos]
	if pending.dispatch == nil {
		pending.dispatch = new(dispatchState)
		p.pending[pos] = pending
	}
	return pending.dispatch
}

func (p *processState) settleable(pos EffectPosition) (effectState, error) {
	if p.exited() {
		return effectState{}, ErrProcessFinished
	}
	pending, ok := p.pending[pos]
	if !ok {
		return effectState{}, ErrEffectNotPending
	}
	return pending, nil
}

func (p *processState) admitSettlement(settled EffectSettled) error {
	pending, err := p.settleable(settled.ID.Position())
	if err != nil {
		return err
	}
	outcome := settled.Outcome
	if pending.effect.Target() == EffectTargetFramework {
		switch outcome.Status() {
		case SettlementStatusUnknown:
			return ErrInvalidLog
		case SettlementStatusSucceeded:
			return p.confirmSignal(pending.effect, outcome)
		}
		return nil
	}
	if pending.unknownOutcome().Valid() && outcome.Status() == SettlementStatusUnknown && !pending.effect.permitsReplay() {
		return ErrEffectReplayForbidden
	}
	return nil
}

func (p *processState) validateResolution(pending effectState, outcome Settlement) error {
	unknown := pending.unknownOutcome()
	if !unknown.Valid() || outcome.Status() == SettlementStatusUnknown {
		return nil
	}
	validator, ok := p.program.Definition().(ResolutionValidator)
	if !ok {
		return nil
	}
	return invokeCallbackErr("Definition.ValidateResolution", func() error {
		return validator.ValidateResolution(pending.effect, pending.operand, unknown, outcome)
	})
}

func (p *processState) settle(settled EffectSettled) {
	pos := settled.ID.Position()
	if settled.Outcome.Status() == SettlementStatusUnknown {
		p.dispatchState(pos).unknownOutcome = settled.Outcome
		return
	}
	effect := p.pending[pos].effect
	p.complete(pos)
	if p.terminal.Valid() {
		return
	}
	if start, ok := effect.ChildStart(); ok {
		child, _ := p.started.Process.Child(start.Key)
		failure, _ := settled.Outcome.Failure()
		p.deliver(StartRejection{Child: child, Failure: failure})
		return
	}
	p.deliver(Completion{Effect: settled.ID, Outcome: settled.Outcome})
}

func (p *processState) complete(pos EffectPosition) {
	delete(p.pending, pos)
	p.progress.CompletedEffects++
}

func (p *processState) startedChildren() uint64 {
	return uint64(len(p.children)) + uint64(len(p.reaped))
}

func (p *processState) child(id ProcessID) (*processState, error) {
	key, _ := id.Key()
	child := p.children[key]
	if child == nil || child.started.Process != id {
		return nil, ErrInvalidChildControl
	}
	return child, nil
}

func (p *processState) hasStarted(key ChildKey) bool {
	_, reaped := p.reaped[key]
	return reaped || p.children[key] != nil
}

func (p *processState) distinctStarts(declared []Effect, queued Inbox) bool {
	reserved := make(map[ChildKey]struct{})
	reserve := func(key ChildKey) bool { return !p.hasStarted(key) && claim(reserved, key, struct{}{}) }
	for _, message := range queued.messages {
		if rejection, ok := message.(StartRejection); ok {
			if key, _ := rejection.Child.Key(); !reserve(key) {
				return false
			}
		}
	}
	for _, pending := range p.pending {
		if start, ok := pending.effect.ChildStart(); ok && !reserve(start.Key) {
			return false
		}
	}
	for _, effect := range declared {
		if start, ok := effect.ChildStart(); ok && !reserve(start.Key) {
			return false
		}
	}
	return true
}

func (p *processState) admitProgram(program ProgramRef, capabilities CapabilitySet) error {
	if build := p.started.Program.Build(); program.Build() != build {
		return fmt.Errorf("%w: a child of build %q was bound by build %q", ErrInvalidProgram, build, program.Build())
	}
	return p.started.Capabilities.admit(capabilities)
}

func (p *processState) admitGrant(requested Budget) error {
	if !p.started.Budget.covers(p.usage(), p.granted.add(requested), p.reservedMessages()) {
		return ErrResourceLimitExceeded
	}
	return nil
}

func (p *processState) admitExit(exited Exited) error {
	if p.exited() || !p.drained() || !p.terminal.equal(exited.Termination) {
		return ErrInvalidLog
	}
	return nil
}

func (p *processState) exit(at time.Time) {
	p.exitedAt = at
	close(p.done)
}

func (p *processState) retain(child *processState) {
	if p.children == nil {
		p.children = make(map[ChildKey]*processState)
	}
	key, _ := child.started.Process.Key()
	p.children[key] = child
	child.parent = p
	p.granted = p.granted.add(child.started.Budget)
	if !child.exited() {
		p.activeChildren++
	}
}

func (p *processState) accounted() bool {
	steps, effects := p.request.Step, p.startedChildren()
	for pos := range p.pending {
		steps = max(steps, pos.Step)
	}
	for _, message := range p.inbox.messages {
		switch answer := message.(type) {
		case Completion:
			steps = max(steps, answer.Effect.Step)
			effects++
		case StartRejection:
			effects++
		}
	}
	return steps <= p.progress.CommittedSteps && effects <= p.progress.CompletedEffects &&
		sumFits(math.MaxUint64, p.progress.CompletedEffects, uint64(len(p.receipts.byID)))
}

func (p *processState) acceptExit(child *processState) {
	p.activeChildren--
	if p.terminal.Valid() {
		key, _ := child.started.Process.Key()
		p.reapChild(key)
		return
	}
	p.deliver(Exit{Child: child.started.Process, Termination: child.terminal})
}

func (p *processState) subtree(yield func(*processState) bool) {
	if p == nil {
		return
	}
	stack := []*processState{p}
	for len(stack) > 0 {
		last := len(stack) - 1
		member := stack[last]
		stack = stack[:last]
		if !yield(member) {
			return
		}
		for _, child := range member.children {
			stack = append(stack, child)
		}
	}
}

func (p *processState) orderedSubtree() []*processState {
	if len(p.children) == 0 {
		return []*processState{p}
	}
	return slices.SortedFunc(p.subtree, func(a, b *processState) int { return a.started.Process.compare(b.started.Process) })
}

func (p *processState) reapChild(key ChildKey) {
	child, retained := p.children[key]
	if !retained {
		return
	}
	var unknown []UnknownEffects
	if len(child.pending) != 0 {
		unknown = append(unknown, child.unknownEffects())
	}
	for _, grandchild := range child.reaped {
		for _, effects := range grandchild.Unknown {
			unknown = append(unknown, effects.below(grandchild.Key))
		}
	}
	slices.SortFunc(unknown, UnknownEffects.compare)
	if p.reaped == nil {
		p.reaped = make(map[ChildKey]ReapedChild)
	}
	p.reaped[key] = ReapedChild{Key: key, SpawnLSN: child.spawnLSN, Budget: child.started.Budget, Unknown: unknown}
	delete(p.children, key)
}

func (p *processState) checkpoint() (ProcessCheckpoint, error) {
	var state ExecutionState
	if p.stateful() {
		var err error
		state, err = snapshotExecution(p.execution)
		if err != nil {
			return ProcessCheckpoint{}, err
		}
	}
	return p.materialize(state), nil
}

func (p *processState) materialize(state ExecutionState) ProcessCheckpoint {
	value := ProcessCheckpoint{
		Started: p.started, SpawnLSN: p.spawnLSN, State: state, Inbox: p.inbox, Progress: p.progress,
		Paused: p.paused, Yielded: p.yielded, WakeAt: p.wakeAt, TerminationRequest: p.request, Terminal: p.terminal, ExitedAt: p.exitedAt,
	}
	value.PriorReceipts = p.receipts.prior(value.Inbox)
	value.ReapedChildren = slices.SortedFunc(maps.Values(p.reaped), ReapedChild.compare)
	value.Waits = p.orderedWaits()
	value.Pending = p.orderedPending()
	return value
}

func (p *processState) inspect(epoch Epoch) ProcessInspection {
	inspected := ProcessInspection{
		ID: p.started.Process, Program: p.started.Program, Status: p.status(), Paused: p.paused, Usage: p.usage(), StartedAt: p.started.At,
		WakeAt: p.wakeAt, RequestedTermination: p.request.Termination,
	}
	if p.exited() {
		inspected.Termination = p.terminal
		inspected.FinishedAt = p.exitedAt
	}
	inspected.Waits = p.pendingWaits()
	inspected.PendingEffects = slices.Grow(inspected.PendingEffects, len(p.pending))
	for pending := range p.effectCheckpoints {
		inspected.PendingEffects = append(inspected.PendingEffects, pending.inspect(epoch, p.started.Process, p.started.Program))
	}
	for _, child := range p.reaped {
		reaped, _ := p.started.Process.Child(child.Key)
		for _, unknown := range child.Unknown {
			process := unknown.process(reaped)
			for _, effect := range unknown.Effects {
				inspected.ReapedEffects = append(inspected.ReapedEffects, EffectCheckpoint(effect).inspect(epoch, process, unknown.Program))
			}
		}
	}
	slices.SortFunc(inspected.ReapedEffects, func(a, b PendingEffect) int { return a.Request.id.Compare(b.Request.id) })
	return inspected
}

func (p *processState) waitPending(binding waitBinding) bool {
	return binding.offeredStep == p.progress.CommittedSteps && !p.receipts.answered(binding.wait.Key)
}

func (p *processState) orderedWaits() []WaitCheckpoint {
	waits := make([]WaitCheckpoint, 0, len(p.waits))
	for _, binding := range p.waits {
		waits = append(waits, WaitCheckpoint{Wait: binding.wait, Pending: p.waitPending(binding)})
	}
	slices.SortFunc(waits, WaitCheckpoint.compare)
	return waits
}

func (p *processState) pendingWaits() []Wait {
	var waits []Wait
	for _, binding := range p.waits {
		if p.waitPending(binding) {
			waits = append(waits, binding.wait)
		}
	}
	slices.SortFunc(waits, Wait.compare)
	return waits
}

func (p *processState) effectCheckpoints(yield func(EffectCheckpoint) bool) {
	positions := make([]EffectPosition, 0, len(p.pending))
	for pos := range p.pending {
		positions = append(positions, pos)
	}
	slices.SortFunc(positions, EffectPosition.Compare)
	for _, pos := range positions {
		if !yield(p.pending[pos].checkpoint(pos)) {
			return
		}
	}
}

func (p *processState) intents(yield func(EffectIntent) bool) {
	for pending := range p.effectCheckpoints {
		if !yield(EffectIntent{ID: pending.Position.ID(p.started.Process), Effect: pending.Effect}) {
			return
		}
	}
}

func (p *processState) orderedPending() []EffectCheckpoint {
	ordered := make([]EffectCheckpoint, 0, len(p.pending))
	for pending := range p.effectCheckpoints {
		ordered = append(ordered, pending)
	}
	return ordered
}

func (p *processState) unknownEffects() UnknownEffects {
	effects := make([]UnknownEffect, 0, len(p.pending))
	for pending := range p.effectCheckpoints {
		effects = append(effects, UnknownEffect(pending))
	}
	return UnknownEffects{Program: p.started.Program, Effects: effects}
}

func hasWakeSource(effects int, children uint64, offered bool, wakeAt time.Time) bool {
	return effects != 0 || children != 0 || offered || !wakeAt.IsZero()
}

func (p *processState) admitStep(step Stepped, limits TreeLimits) error {
	if !p.canStep(step.At) || step.Step != p.progress.CommittedSteps+1 || !p.request.admits(step) {
		return ErrInvalidLog
	}
	transition := step.Transition
	if transition.kind == TransitionKindTerminate && !step.Terminating {
		return fmt.Errorf("%w: no termination was requested", ErrInvalidTransition)
	}
	_, left, err := p.inbox.split(step)
	if err != nil {
		return err
	}
	_, charge := UsageFromRecord(step)
	if err := p.admitResources(limits, charge, len(left.messages), len(left.signals)); err != nil {
		return err
	}
	if slices.ContainsFunc(transition.effects, Effect.startsChild) && !p.distinctStarts(transition.effects, left) {
		return fmt.Errorf("%w: child key already names another child", ErrInvalidTransition)
	}
	if p.suspends(step) && !hasWakeSource(len(p.pending)+len(transition.effects), p.activeChildren, len(transition.waits) != 0, transition.wakeAt) {
		return fmt.Errorf("%w: yield has no input or work to await", ErrInvalidTransition)
	}
	if err := p.admitWaits(transition.waits, left); err != nil {
		return err
	}
	for _, effect := range transition.effects {
		if err := p.started.Program.admitEffect(effect, p.started.Capabilities); err != nil {
			return err
		}
	}
	return nil
}

func (p *processState) admitWaits(waits []Wait, queued Inbox) error {
	answered := 0
	for _, wait := range waits {
		if captured, exists := p.waits[wait.Key]; exists && !captured.wait.equal(wait) {
			return fmt.Errorf("%w: wait key cannot change its contract", ErrInvalidTransition)
		}
		if p.receipts.answered(wait.Key) {
			answered++
		}
	}
	if answered == 0 {
		return nil
	}
	for _, message := range queued.messages {
		if signal, ok := message.(Signal); ok {
			if _, offered := slices.BinarySearchFunc(waits, signal.Wait(), Wait.compareKey); offered {
				answered--
			}
		}
	}
	if answered != 0 {
		return fmt.Errorf("%w: answered wait key cannot be reused", ErrInvalidTransition)
	}
	return nil
}

func (p *processState) result() Result[Payload] {
	if !p.exited() {
		return Result[Payload]{}
	}
	return Result[Payload]{process: p.started.Process, startedAt: p.started.At, finishedAt: p.exitedAt, termination: p.terminal, usage: p.usage()}
}

func (p *processState) usage() Usage {
	return p.progress.usage(len(p.pending), uint64(len(p.receipts.byID)), p.activeChildren)
}

func (p *processState) reservedMessages() uint64 {
	return uint64(len(p.pending)) + p.activeChildren
}

func (p *processState) admitResources(limits TreeLimits, charge Usage, messages, signals int) error {
	usage, err := p.usage().add(charge)
	if err != nil {
		return err
	}
	reserved := p.reservedMessages() + charge.PreparedEffects
	if !sumFits(math.MaxUint64, usage.AcceptedMessages, reserved) {
		return ErrCounterExhausted
	}
	if !p.started.Budget.covers(usage, p.granted, reserved) {
		return ErrResourceLimitExceeded
	}
	if !sumFits(limits.MaxPendingMessages, uint64(messages), reserved) || !sumFits(limits.MaxPendingMessages, uint64(signals)) {
		return ErrResourceLimitExceeded
	}
	return nil
}
