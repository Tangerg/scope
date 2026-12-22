package run

import (
	"context"
	"fmt"
	"maps"
	"math"
	"slices"
	"strings"
	"time"
)

// The pending map owns the position. A declared Effect needs no mutable
// dispatch state until it streams across retries or has an Unknown outcome.
type effectState struct {
	effect   Effect
	operand  any
	dispatch *dispatchState
}

type dispatchState struct {
	unknown Settlement
	stream  *deltaEmitter
}

func (e effectState) unknown() Settlement {
	if e.dispatch == nil {
		return Settlement{}
	}
	return e.dispatch.unknown
}

func (e effectState) checkpoint(pos EffectPosition) PendingCheckpoint {
	return PendingCheckpoint{Position: pos, Effect: e.effect, Outcome: e.unknown()}
}

// A withdrawn key stays bound to the first contract until its answer
// leaves the inbox. Only the last committed Step can offer the key.
type waitBinding struct {
	wait      Wait
	offeredAt uint64
}

type processState struct {
	done        chan struct{}
	nextReady   *processState
	started     Started
	messages    []Message
	nextMessage int
	receipts    signalReceipts
	spawnLSN    LSN
	children    map[ChildKey]*processState
	reaped      map[ChildKey]ReapedChild
	waits       map[WaitKey]waitBinding
	pending     map[EffectPosition]effectState
	// Admission reads this count on every Step and signal. Recovery
	// rebuilds it from the retained children.
	activeChildren uint64
	progress       ProcessProgress
	allocated      allocation
	paused         bool
	yielded        bool
	terminal       Termination
	exitedAt       time.Time
	execution      Execution
	program        Program[Payload, Payload]
}

func newProcessState(started Started) *processState {
	return &processState{done: make(chan struct{}), started: started}
}

func (p *processState) exited() bool { return !p.exitedAt.IsZero() }

func (p *processState) status() Status {
	switch {
	case p.exited():
		return p.terminal.Status()
	case p.terminal.Valid():
		return StatusDraining
	case p.paused:
		return StatusPaused
	case p.yielded:
		return StatusWaiting
	default:
		return StatusRunning
	}
}

func (p *processState) applyRecord(ctx context.Context, entry Entry, limits TreeLimits, mode foldMode) (Inbox, error) {
	switch value := entry.Record.(type) {
	case Stepped:
		if mode != commitAdmitted {
			if err := p.admitStep(&value, limits); err != nil {
				return Inbox{}, entry.rejected(err)
			}
		}
		var operands effectOperands
		if mode == replayHistory {
			var err error
			if operands, err = p.verifyStep(ctx, value); err != nil {
				return Inbox{}, err
			}
		}
		consumed := p.advance(value)
		p.supply(operands)
		return consumed, nil
	case EffectSettled:
		pos := value.ID.Position()
		var pending effectState
		if mode == commitAdmitted {
			pending = p.pending[pos]
		} else {
			var err error
			pending, err = p.settleable(pos)
			if err != nil {
				return Inbox{}, entry.rejected(err)
			}
			if err = p.admitSettlement(pending, value.Outcome); err != nil {
				return Inbox{}, entry.rejected(err)
			}
		}
		if mode == replayHistory {
			if err := p.validateResolution(pending, value.Outcome); err != nil {
				return Inbox{}, err
			}
		}
		p.settle(pending, value)
	case SignalAdmitted:
		if mode == commitAdmitted {
			p.receipts.index(value.Signal.receipt, 1)
		} else {
			signals := []Signal{value.Signal}
			if err := p.admitSignals(signals, limits); err != nil {
				return Inbox{}, entry.rejected(err)
			}
			value.Signal = signals[0]
			if err := p.receipts.record(value.Signal); err != nil {
				return Inbox{}, entry.rejected(err)
			}
		}
		p.deliver(value.Signal)
	case ControlRequested:
		if mode != commitAdmitted {
			if err := p.admitControl(value.Kind); err != nil {
				return Inbox{}, entry.rejected(err)
			}
		}
		p.control(value)
	case ExecutionFailed:
		if err := p.failExecution(value.Failure); err != nil {
			return Inbox{}, entry.rejected(err)
		}
	default:
		return Inbox{}, ErrInvalidLog
	}
	return Inbox{}, nil
}

func (p *processState) control(control ControlRequested) {
	switch control.Kind {
	case ControlPause:
		p.paused = true
		p.compactInbox()
	case ControlResume:
		p.paused = false
	default:
		p.terminate(control.termination())
	}
}

// An exited process answers every control with ErrProcessFinished.
func (p *processState) admitControl(kind ControlKind) error {
	if p.exited() {
		return ErrProcessFinished
	}
	var accepted bool
	switch kind {
	case ControlPause:
		accepted = !p.terminal.Valid() && !p.paused
	case ControlResume:
		accepted = !p.terminal.Valid() && p.paused
	default:
		accepted = kind.Valid()
	}
	if !accepted {
		return ErrInvalidProcessControl
	}
	return nil
}

// drained reports whether nothing p started can delay its Exit: every child
// has exited, and every Effect it still holds settled Unknown. Only the Host
// can learn an Unknown outcome, and no later Step can consume it, so the
// Unknown stays on the exited process as evidence instead of withholding the
// Exit its recorded termination already decided.
func (p *processState) drained() bool {
	if p.activeChildren != 0 {
		return false
	}
	for _, pending := range p.pending {
		if !pending.unknown().Valid() {
			return false
		}
	}
	return true
}

// A pause prevents dispatch but cannot invalidate a Step already in flight.
func (p *processState) canStep() bool { return !p.terminal.Valid() && !p.yielded }

func (p *processState) ready() bool { return !p.paused && p.canStep() }

// The batch owns its signal values. Admission enriches only the payload's
// schema check, preserving the canonical bytes and original receipt.
func (p *processState) admitSignals(signals []Signal, limits TreeLimits) error {
	if p.terminal.Valid() {
		return ErrProcessFinished
	}
	for i := range signals {
		signal := &signals[i]
		var payload Payload
		var err error
		if key := signal.Wait(); key.Valid() {
			binding, found := p.waits[key]
			if !found || !p.waitPending(binding) {
				return ErrSignalRejected
			}
			payload, err = binding.wait.AdmitAnswer(signal.payload)
		} else if p.program.Valid() {
			payload, err = p.program.descriptor.AdmitSignal(signal.payload)
		} else {
			// Inspection has no bound Program.
			continue
		}
		if err != nil {
			return err
		}
		signal.payload = payload
	}
	return p.admitResources(limits, Usage{AcceptedMessages: uint64(len(signals))}, 0)
}

func (p *processState) inbox() Inbox {
	return Inbox{messages: p.messages[p.nextMessage:]}
}

func (p *processState) deliver(message Message) {
	p.messages = append(p.messages, message)
	p.yielded = false
}

// Strategies can retain a delivery, so a consumed slot cannot be cleared
// or reused. Compact geometrically while running and release the whole
// prefix before the process stops running or publishes a durable snapshot.
func (p *processState) compactInbox() {
	if p.nextMessage == 0 {
		return
	}
	p.messages = slices.Clone(p.messages[p.nextMessage:])
	p.nextMessage = 0
}

func (p *processState) consume(messages Inbox) {
	for _, message := range messages.All {
		switch value := message.(type) {
		case Exit:
			key, _ := value.Child.Key()
			p.reapChild(key)
		case Signal:
			delete(p.waits, value.Wait())
		}
	}
	p.nextMessage += messages.Len()
	if !p.ready() || p.nextMessage >= p.inbox().Len() {
		p.compactInbox()
	}
}

// verifyStep re-executes a committed Step against the restored Execution. A
// different Transition proves the Definition is not deterministic over its
// inputs, so continuing would diverge from what the log already promised.
func (p *processState) verifyStep(ctx context.Context, stepped Stepped) (effectOperands, error) {
	turn := Turn{Process: stepped.Process, Step: stepped.Step, Messages: p.inbox().prefix(stepped.Delivered)}
	transition, operands, err := stepExecution(restoreContext{Context: ctx}, p.execution, turn)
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
	consumed := p.inbox().prefix(transition.consumed)
	if termination, ends := transition.termination(); ends {
		p.terminate(termination)
		return consumed
	}
	p.yielded = stepped.suspends(p.inbox())
	p.consume(consumed)
	if len(transition.waits) != 0 && p.waits == nil {
		p.waits = make(map[WaitKey]waitBinding, len(transition.waits))
	}
	for _, wait := range transition.waits {
		p.waits[wait.Key] = waitBinding{wait: wait, offeredAt: stepped.Step}
	}
	for intent := range stepped.Intents() {
		p.prepare(intent.ID.Position(), intent.Effect, Settlement{}, len(transition.effects))
	}
	return consumed
}

// failExecution records a Step the runtime rejected or a state it could not
// capture, which can also happen while the process waits. The process then
// drains its children and pending Effects before it can exit.
func (p *processState) failExecution(failure Failure) error {
	if p.terminal.Valid() {
		return ErrInvalidLog
	}
	p.terminate(failure.termination())
	return nil
}

// The whole subtree enters draining in the same fold. A crash cannot
// leave a runnable descendant behind a terminal parent. Natural completion
// preserves outcomes that children already decided before their owner.
func (p *processState) terminate(termination Termination) {
	descendant := termination.descendant()
	for member := range p.subtree {
		next := termination
		if member != p {
			if termination.cause == TerminationCauseInvalid && member.terminal.Valid() {
				continue
			}
			next = descendant
		}
		if !member.exited() && member.terminal.accepts(next.Cause()) {
			member.drain(next)
		}
	}
}

func (p *processState) drain(termination Termination) {
	p.terminal = termination
	p.execution = nil
	p.messages = nil
	p.nextMessage = 0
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
	p.paused, p.yielded = false, false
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

// A Step and a restored checkpoint introduce each pending identity once.
// Repeated Unknown outcomes update that identity without reserving it again.
func (p *processState) prepare(pos EffectPosition, effect Effect, unknown Settlement, batchSize int) {
	if p.pending == nil {
		p.pending = make(map[EffectPosition]effectState, batchSize)
	}
	state := effectState{effect: effect}
	if unknown.Valid() {
		state.dispatch = &dispatchState{unknown: unknown}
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

// Recorded settlements must prove their origin before a Definition sees
// the evidence. The writer establishes these facts when it runs each Effect.
func (p *processState) admitSettlement(pending effectState, outcome Settlement) error {
	if pending.effect.Target() == EffectTargetFramework {
		switch outcome.Status() {
		case SettlementStatusUnknown:
			return ErrInvalidLog
		case SettlementStatusSucceeded:
			return p.confirmSignal(pending.effect, outcome)
		}
		return nil
	}
	if pending.unknown().Valid() && outcome.Status() == SettlementStatusUnknown && !pending.effect.permitsReplay() {
		return ErrEffectReplayForbidden
	}
	return nil
}

func (p *processState) validateResolution(pending effectState, outcome Settlement) error {
	unknown := pending.unknown()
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

func (p *processState) settle(pending effectState, settled EffectSettled) {
	if settled.Outcome.Status() == SettlementStatusUnknown {
		p.dispatchState(settled.ID.Position()).unknown = settled.Outcome
		return
	}
	p.complete(settled.ID.Position())
	if p.terminal.Valid() {
		return
	}
	// The only settlement of a start is its failure; Spawned records success.
	if start, ok := pending.effect.ChildStart(); ok {
		child, _ := p.started.Process.Child(start.Key)
		failure, _ := settled.Outcome.Failure()
		p.deliver(Rejection{Child: child, Failure: failure})
		return
	}
	p.deliver(Completion{Effect: settled.ID, Outcome: settled.Outcome})
}

func (p *processState) complete(pos EffectPosition) {
	delete(p.pending, pos)
	p.progress.CompletedEffects++
}

// startedChildren counts every child this process has started, reaped or not,
// because each one permanently claimed a key.
func (p *processState) startedChildren() uint64 {
	return uint64(len(p.children)) + uint64(len(p.reaped))
}

// A child key is local to a parent. A matching key from another subtree
// gives the caller no control over the retained child.
func (p *processState) child(id ProcessID) (*processState, error) {
	key, _ := id.Key()
	child := p.children[key]
	if child == nil || child.started.Process != id {
		return nil, ErrInvalidChildControl
	}
	return child, nil
}

func (p *processState) adopted(key ChildKey) bool {
	_, reaped := p.reaped[key]
	return reaped || p.children[key] != nil
}

// distinctStarts reports whether every child start the parent has yet to learn
// the end of, and every one in declared, names a different new child. A key is
// free again only after a Step consumes the Rejection that names it.
func (p *processState) distinctStarts(declared []Effect, consumed uint32) bool {
	claimed := make(map[ChildKey]struct{})
	available := func(key ChildKey) bool { return !p.adopted(key) && claim(claimed, key) }
	for _, message := range p.inbox().messages[consumed:] {
		if rejection, ok := message.(Rejection); ok {
			if key, _ := rejection.Child.Key(); !available(key) {
				return false
			}
		}
	}
	for _, pending := range p.pending {
		if start, ok := pending.effect.ChildStart(); ok && !available(start.Key) {
			return false
		}
	}
	for _, effect := range declared {
		if start, ok := effect.ChildStart(); ok && !available(start.Key) {
			return false
		}
	}
	return true
}

func (p *processState) permitsChild(spec ChildSpec) error {
	if spec.ProgramRef.Build() != p.started.Program.Build() {
		return ErrInvalidProgram
	}
	if !p.started.Capabilities.Allows(spec.Capabilities) {
		return ErrResourceLimitExceeded
	}
	return nil
}

// A child grant is charged for the life of the tree, even after reaping.
func (p *processState) childGrant(requested Budget) (allocation, error) {
	allocated, ok := p.started.Budget.allocate(p.allocated, requested)
	if !ok || !p.coversGrant(allocated) {
		return allocation{}, ErrResourceLimitExceeded
	}
	return allocated, nil
}

func (p *processState) coversGrant(allocated allocation) bool {
	return p.started.Budget.covers(p.usage(), allocated, p.reservedMessages())
}

func (p *processState) finish(at time.Time) {
	p.exitedAt = at
	close(p.done)
}

// Checkpoints can also retain children whose Exit is already in the inbox.
func (p *processState) retain(key ChildKey, child *processState) {
	if p.children == nil {
		p.children = make(map[ChildKey]*processState)
	}
	p.children[key] = child
	if !child.exited() {
		p.activeChildren++
	}
}

func (p *processState) childExited(child *processState) {
	p.activeChildren--
	if p.terminal.Valid() {
		key, _ := child.started.Process.Key()
		p.reapChild(key)
		return
	}
	p.deliver(Exit{Child: child.started.Process, Termination: child.terminal})
}

// subtree includes p and its unreaped descendants. A missing root has no members.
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
	child := p.children[key]
	// An exited child has already reaped every child of its own, and every
	// Effect it still holds settled Unknown.
	descendants := uint64(len(child.reaped))
	var unknown []ReapedEffects
	for _, reaped := range child.reaped {
		descendants += reaped.Descendants
		unknown = append(unknown, reaped.Unknown...)
	}
	if len(child.pending) > 0 {
		unknown = append(unknown, ReapedEffects{Process: child.started.Process, Program: child.started.Program, Effects: child.orderedPending()})
	}
	slices.SortFunc(unknown, func(a, b ReapedEffects) int { return a.Process.compare(b.Process) })
	if p.reaped == nil {
		p.reaped = make(map[ChildKey]ReapedChild)
	}
	p.reaped[key] = ReapedChild{Key: key, SpawnLSN: child.spawnLSN, Budget: child.started.Budget, Descendants: descendants, Unknown: unknown}
	delete(p.children, key)
}

// ownsState reports whether the Strategy holds progress to capture: Start
// creates a process that has not stepped, and nothing resumes one that ended.
func (p *processState) ownsState() bool {
	return !p.terminal.Valid() && p.progress.CommittedSteps != 0
}

func (p *processState) checkpoint() (ProcessCheckpoint, error) {
	var state ExecutionState
	if p.ownsState() {
		var err error
		state, err = captureExecution(p.execution)
		if err != nil {
			return ProcessCheckpoint{}, err
		}
	}
	p.compactInbox()
	return p.materialize(state), nil
}

func (p *processState) materialize(state ExecutionState) ProcessCheckpoint {
	value := ProcessCheckpoint{Started: p.started, SpawnLSN: p.spawnLSN, State: state, Inbox: p.inbox(), Progress: p.progress, Paused: p.paused, Yielded: p.yielded}
	if p.terminal.Valid() {
		terminal := p.terminal
		value.Terminal = &terminal
	}
	if p.exited() {
		value.ExitedAt = new(p.exitedAt)
	}
	value.PriorReceipts = p.receipts.prior(value.Inbox)
	value.ReapedChildren = slices.SortedFunc(maps.Values(p.reaped), func(a, b ReapedChild) int { return strings.Compare(a.Key.String(), b.Key.String()) })
	value.Waits = p.orderedWaits()
	value.Pending = p.orderedPending()
	return value
}

func (p *processState) inspect(epoch Epoch) ProcessInspection {
	inspected := ProcessInspection{ID: p.started.Process, Program: p.started.Program, Status: p.status(), Usage: p.usage(), StartedAt: p.started.At}
	if p.exited() {
		inspected.Termination = p.terminal
		inspected.FinishedAt = p.exitedAt
	}
	inspected.Waits = p.pendingWaits()
	inspected.PendingEffects = slices.Grow(inspected.PendingEffects, len(p.pending))
	for pending := range p.pendingCheckpoints {
		inspected.PendingEffects = append(inspected.PendingEffects, pending.inspect(epoch, p.started.Process, p.started.Program))
	}
	var groups []*ReapedEffects
	var count int
	for _, child := range p.reaped {
		for i := range child.Unknown {
			group := &child.Unknown[i]
			groups = append(groups, group)
			count += len(group.Effects)
		}
	}
	slices.SortFunc(groups, func(a, b *ReapedEffects) int { return a.Process.compare(b.Process) })
	inspected.ReapedUnknown = slices.Grow(inspected.ReapedUnknown, count)
	for _, group := range groups {
		for _, pending := range group.Effects {
			inspected.ReapedUnknown = append(inspected.ReapedUnknown, pending.inspect(epoch, group.Process, group.Program))
		}
	}
	return inspected
}

func (p *processState) waitPending(binding waitBinding) bool {
	return binding.offeredAt == p.progress.CommittedSteps && !p.receipts.answered(binding.wait.Key)
}

func (p *processState) orderedWaits() []WaitCheckpoint {
	waits := make([]WaitCheckpoint, 0, len(p.waits))
	for _, binding := range p.waits {
		waits = append(waits, WaitCheckpoint{Wait: binding.wait, Pending: p.waitPending(binding)})
	}
	slices.SortFunc(waits, func(a, b WaitCheckpoint) int { return a.Wait.compare(b.Wait) })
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

func (p *processState) pendingCheckpoints(yield func(PendingCheckpoint) bool) {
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

func (p *processState) orderedPending() []PendingCheckpoint {
	ordered := make([]PendingCheckpoint, 0, len(p.pending))
	for pending := range p.pendingCheckpoints {
		ordered = append(ordered, pending)
	}
	return ordered
}

// A suspended process needs a future completion, exit or wait answer.
// An already delivered message cannot wake it a second time.
func hasWakeSource(effects int, children uint64, offer bool) bool {
	return effects != 0 || children != 0 || offer
}

func (p *processState) admitStep(step *Stepped, limits TreeLimits) error {
	if !p.canStep() || step.Step != p.progress.CommittedSteps+1 {
		return ErrInvalidLog
	}
	transition, delivered := step.Transition, step.Delivered
	if !transition.Valid() || transition.consumed > delivered || uint64(delivered) > uint64(p.inbox().Len()) {
		return ErrInvalidTransition
	}
	_, charge := UsageFromRecord(*step)
	if err := p.admitResources(limits, charge, transition.consumed); err != nil {
		return err
	}
	if slices.ContainsFunc(transition.effects, Effect.startsChild) && !p.distinctStarts(transition.effects, transition.consumed) {
		return fmt.Errorf("%w: child key already names another child", ErrInvalidTransition)
	}
	if step.suspends(p.inbox()) && !hasWakeSource(len(p.pending)+len(transition.effects), p.activeChildren, len(transition.waits) != 0) {
		return fmt.Errorf("%w: yield has no input or work to await", ErrInvalidTransition)
	}
	if err := p.admitWaits(transition.waits, delivered); err != nil {
		return err
	}
	if transition.output.Valid() && p.program.Valid() {
		output, err := p.program.descriptor.AdmitOutput(transition.output)
		if err != nil {
			return err
		}
		step.Transition.output = output
	}
	for _, effect := range transition.effects {
		if err := p.started.Program.admitEffect(effect, p.started.Capabilities); err != nil {
			return err
		}
	}
	return nil
}

// admitWaits keeps each wait key bound to one contract and one answer.
func (p *processState) admitWaits(waits []Wait, delivered uint32) error {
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
	// A Step may still offer a key answered after its delivery snapshot.
	// Each key and each admitted answer occur at most once.
	for _, message := range p.inbox().messages[delivered:] {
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

// Every pending Effect owes one message. A successful start transfers that
// obligation to the active child until its Exit.
func (p *processState) reservedMessages() uint64 {
	return uint64(len(p.pending)) + p.activeChildren
}

// Check the projected usage before committing a Step or signal batch.
// Recovery applies the same limits to the restored obligations with zero charge.
func (p *processState) admitResources(limits TreeLimits, charge Usage, consumed uint32) error {
	usage, err := p.usage().add(charge)
	if err != nil {
		return err
	}
	reserved := p.reservedMessages() + charge.PreparedEffects
	if !resourceQuantitiesFit(math.MaxUint64, usage.AcceptedMessages, reserved) {
		return ErrCounterExhausted
	}
	if !p.started.Budget.covers(usage, p.allocated, reserved) {
		return ErrResourceLimitExceeded
	}
	remaining := uint64(p.inbox().Len()) - uint64(consumed)
	if !resourceQuantitiesFit(limits.MaxPendingMessages, remaining, charge.AcceptedMessages, reserved) {
		return ErrResourceLimitExceeded
	}
	return nil
}
