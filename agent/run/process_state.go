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

// The pending map owns the EffectID. An admitted settlement stays here
// only while its outcome is unknown.
type effectState struct {
	effect  Effect
	unknown Settlement
}

func (e effectState) checkpoint(id EffectID) PendingCheckpoint {
	return PendingCheckpoint{Intent: EffectIntent{ID: id, Effect: e.effect}, Outcome: e.unknown}
}

// A withdrawn key stays bound to the first contract until its answer
// leaves the inbox. Only the last committed Step can offer the key.
type waitBinding struct {
	wait      Wait
	offeredAt uint64
}

type processState struct {
	done        chan struct{}
	queued      bool
	started     Started
	messages    []Message
	nextMessage int
	receipts    signalReceipts
	spawnLSN    LSN
	children    map[ChildKey]*processState
	reaped      map[ChildKey]ReapedChild
	waits       map[WaitKey]waitBinding
	pending     map[EffectID]effectState
	usage       Usage
	allocated   allocation
	paused      bool
	yielded     bool
	terminal    Termination
	exitedAt    time.Time
	execution   Execution
	program     Program[Payload, Payload]
}

func newProcessState(started Started) *processState {
	return &processState{done: make(chan struct{}), started: started, pending: make(map[EffectID]effectState)}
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

// drained reports whether a terminal p may exit: every child has exited and
// been reaped, and every Effect it still holds settled Unknown. Only the Host
// can learn an Unknown outcome, and no later Step can consume it, so the
// Unknown stays on the exited process as evidence instead of withholding the
// Exit its recorded termination already decided.
func (p *processState) drained() bool {
	if len(p.children) != 0 {
		return false
	}
	for _, pending := range p.pending {
		if !pending.unknown.Valid() {
			return false
		}
	}
	return true
}

// A pause prevents dispatch but cannot invalidate a Step already in flight.
func (p *processState) canStep() bool { return !p.terminal.Valid() && !p.yielded }

func (p *processState) ready() bool { return !p.paused && p.canStep() }

func (p *processState) admitSignals(signals []Signal, limits TreeLimits) error {
	for _, signal := range signals {
		if err := p.admissible(signal); err != nil {
			return err
		}
	}
	return p.admitMessages(limits, 0, nil, uint64(len(signals)))
}

// admissible enforces the process's contract for a new signal. The receipt
// index owns signal identity and whether a wait has already been answered.
func (p *processState) admissible(signal Signal) error {
	if p.terminal.Valid() {
		return ErrProcessFinished
	}
	if signal.Wait().Valid() {
		binding, found := p.waits[signal.Wait()]
		if !found || !p.waitPending(binding) {
			return ErrSignalRejected
		}
		return binding.wait.Admits(signal.Payload())
	}
	// Replay folds records before recovery binds the Program, which then
	// validates every retained unaddressed Signal itself.
	if !p.program.Valid() {
		return nil
	}
	return p.program.descriptor.ValidateSignal(signal.Payload())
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
func (p *processState) verifyStep(ctx context.Context, stepped Stepped) error {
	turn := Turn{Process: stepped.Process, Step: stepped.Step, Messages: p.inbox().prefix(stepped.Delivered)}
	transition, err := stepExecution(restoreContext{Context: ctx}, p.execution, turn)
	if ctxErr := ctx.Err(); err != nil && ctxErr != nil {
		return ctxErr
	}
	if err != nil || !transition.equal(stepped.Transition) {
		return fmt.Errorf("%w: process %s step %d", ErrNondeterministicStep, stepped.Process, stepped.Step)
	}
	return nil
}

func (p *processState) advance(stepped Stepped) Inbox {
	transition := stepped.Transition
	consumed := p.inbox().prefix(transition.consumed)
	switch transition.kind {
	case TransitionKindComplete:
		p.terminate(Termination{output: transition.output})
		return consumed
	case TransitionKindFail:
		p.terminate(Termination{failure: transition.failure})
		return consumed
	}
	p.yielded = transition.kind == TransitionKindYield && int(stepped.Delivered) == p.inbox().Len()
	p.consume(consumed)
	if len(transition.waits) != 0 && p.waits == nil {
		p.waits = make(map[WaitKey]waitBinding, len(transition.waits))
	}
	for _, wait := range transition.waits {
		p.waits[wait.Key] = waitBinding{wait: wait, offeredAt: stepped.Step}
	}
	for intent := range stepped.Intents() {
		p.pending[intent.ID] = effectState{effect: intent.Effect}
	}
	return consumed
}

// failExecution records a Step the runtime rejected; the process then drains
// its children and pending Effects before it can exit.
func (p *processState) failExecution(failure Failure) error {
	if !p.canStep() {
		return ErrInvalidLog
	}
	p.terminate(Termination{failure: failure})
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
	for key, child := range p.children {
		if child.exited() {
			p.reapChild(key)
		}
	}
	p.waits = nil
	p.paused, p.yielded = false, false
}

func (p *processState) confirmSignal(effect Effect, outcome Settlement) error {
	if _, start := effect.operation.(*ChildSpec); start {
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

// settleable is the one rule deciding whether a settlement of id may be
// recorded. Host commands apply it before append and the fold applies it
// again, so no log can settle an Effect after its process exited.
func (p *processState) settleable(id EffectID) (effectState, error) {
	if p.exited() {
		return effectState{}, ErrProcessFinished
	}
	pending, ok := p.pending[id]
	if !ok {
		return effectState{}, ErrEffectNotPending
	}
	return pending, nil
}

func (p *processState) validateResolution(pending effectState, outcome Settlement) error {
	if !pending.unknown.Valid() || outcome.Status() == SettlementStatusUnknown {
		return nil
	}
	validator, ok := p.program.Definition().(ResolutionValidator)
	if !ok {
		return nil
	}
	return invokeCallbackErr("Definition.ValidateResolution", func() error {
		return validator.ValidateResolution(pending.effect, pending.unknown, outcome)
	})
}

func (p *processState) settle(pending effectState, settled EffectSettled) {
	if settled.Outcome.Status() == SettlementStatusUnknown {
		pending.unknown = settled.Outcome
		p.pending[settled.ID] = pending
		return
	}
	delete(p.pending, settled.ID)
	if !p.terminal.Valid() {
		p.deliver(Completion{Effect: settled.ID, Outcome: settled.Outcome})
	}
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

// childDebit is the static half of child admission: what p grants a child with
// these terms. Live admission and checkpoint restoration both apply it, so a
// restored tree can never hold a grant admission would have refused.
func (p *processState) childDebit(spec ChildSpec) (allocation, error) {
	if spec.ProgramRef.Build() != p.started.Program.Build() {
		return allocation{}, ErrInvalidProgram
	}
	if !p.started.Capabilities.Allows(spec.Capabilities) {
		return allocation{}, ErrResourceLimitExceeded
	}
	debit, allowed := p.started.Budget.allocation(spec.Budget)
	if !allowed {
		return allocation{}, ErrResourceLimitExceeded
	}
	return debit, nil
}

func (p *processState) retain(key ChildKey, child *processState) {
	if p.children == nil {
		p.children = make(map[ChildKey]*processState)
	}
	p.children[key] = child
}

func (p *processState) activeChildren() uint64 {
	var count uint64
	for _, child := range p.children {
		if !child.exited() {
			count++
		}
	}
	return count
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

func (p *processState) reapChild(key ChildKey) {
	child := p.children[key]
	// An exited child has already reaped every child of its own, and every
	// Effect it still holds settled Unknown.
	descendants := uint64(len(child.reaped))
	var unknown []UnknownEffect
	for _, reaped := range child.reaped {
		descendants += reaped.Descendants
		unknown = append(unknown, reaped.Unknown...)
	}
	for id, pending := range child.pending {
		unknown = append(unknown, UnknownEffect{Program: child.started.Program, Effect: pending.checkpoint(id)})
	}
	slices.SortFunc(unknown, func(a, b UnknownEffect) int { return a.Effect.Intent.ID.Compare(b.Effect.Intent.ID) })
	if p.reaped == nil {
		p.reaped = make(map[ChildKey]ReapedChild)
	}
	p.reaped[key] = ReapedChild{Key: key, SpawnLSN: child.spawnLSN, Budget: child.started.Budget, Descendants: descendants, Unknown: unknown}
	delete(p.children, key)
}

func (p *processState) checkpoint() (ProcessCheckpoint, error) {
	var state ExecutionState
	if !p.terminal.Valid() {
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
	value := ProcessCheckpoint{Started: p.started, SpawnLSN: p.spawnLSN, State: state, Inbox: p.inbox(), Usage: p.usage, Paused: p.paused, Yielded: p.yielded}
	if p.terminal.Valid() {
		terminal := p.terminal
		value.Terminal = &terminal
	}
	if p.exited() {
		value.ExitedAt = new(p.exitedAt)
	}
	value.Receipts = slices.SortedFunc(maps.Values(p.receipts.byID), func(a, b SignalReceipt) int { return strings.Compare(a.ID.String(), b.ID.String()) })
	value.ReapedChildren = slices.SortedFunc(maps.Values(p.reaped), func(a, b ReapedChild) int { return strings.Compare(a.Key.String(), b.Key.String()) })
	value.Waits = p.orderedWaits()
	value.Pending = p.orderedPending()
	return value
}

func (p *processState) inspect(epoch Epoch) ProcessInspection {
	inspected := ProcessInspection{ID: p.started.Process, Program: p.started.Program, Status: p.status(), Usage: p.usage, StartedAt: p.started.At}
	if p.exited() {
		inspected.Termination = p.terminal
		inspected.FinishedAt = p.exitedAt
	}
	inspected.Waits = p.pendingWaits()
	inspected.PendingEffects = slices.Grow(inspected.PendingEffects, len(p.pending))
	for _, pending := range p.orderedPending() {
		inspected.PendingEffects = append(inspected.PendingEffects, pending.inspect(epoch, p.started.Program))
	}
	for _, key := range slices.SortedFunc(maps.Keys(p.reaped), func(a, b ChildKey) int { return strings.Compare(a.String(), b.String()) }) {
		for _, unknown := range p.reaped[key].Unknown {
			inspected.ReapedUnknown = append(inspected.ReapedUnknown, unknown.Effect.inspect(epoch, unknown.Program))
		}
	}
	return inspected
}

func (p *processState) waitPending(binding waitBinding) bool {
	return binding.offeredAt == p.usage.CommittedSteps && !p.receipts.answered(binding.wait.Key)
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

func (p *processState) orderedPending() []PendingCheckpoint {
	ordered := make([]PendingCheckpoint, 0, len(p.pending))
	for id, pending := range p.pending {
		ordered = append(ordered, pending.checkpoint(id))
	}
	slices.SortFunc(ordered, func(a, b PendingCheckpoint) int { return a.Intent.ID.Compare(b.Intent.ID) })
	return ordered
}

func (p *processState) admitStep(step Stepped, limits TreeLimits) error {
	if !p.canStep() || step.Step != p.usage.CommittedSteps+1 {
		return ErrInvalidLog
	}
	transition, delivered := step.Transition, step.Delivered
	if !transition.Valid() || transition.consumed > delivered || uint64(delivered) > uint64(p.inbox().Len()) {
		return ErrInvalidTransition
	}
	if err := p.admitStepResources(len(transition.effects)); err != nil {
		return err
	}
	if err := p.admitMessages(limits, uint64(transition.consumed), transition.effects, 0); err != nil {
		return err
	}
	if transition.kind == TransitionKindYield && len(transition.effects) == 0 && len(transition.waits) == 0 && p.activeChildren() == 0 && len(p.pending) == 0 && p.inbox().Len() == int(delivered) {
		return fmt.Errorf("%w: yield has no input or work to await", ErrInvalidTransition)
	}
	if err := p.admitWaits(transition.waits, delivered); err != nil {
		return err
	}
	if transition.output.Valid() && p.program.Valid() {
		if err := p.program.descriptor.ValidateOutput(transition.output); err != nil {
			return err
		}
	}
	for _, effect := range transition.effects {
		if err := p.admitEffect(effect); err != nil {
			return err
		}
	}
	return nil
}

// admitEffect is the one rule deciding whether p may declare effect: its Start
// grant must cover the capabilities the Effect's policy requires, and a
// dispatcher Effect needs a Dispatcher. A fold without a bound Program, as in
// inspection, cannot check the Dispatcher; recovery binds each Program before
// it folds that Program's Steps.
func (p *processState) admitEffect(effect Effect) error {
	if err := p.started.permits(effect.Policy()); err != nil {
		return err
	}
	if p.program.Valid() && effect.Target() == EffectTargetDispatcher && p.program.dispatcher == nil {
		return fmt.Errorf("%w: the Program has no Dispatcher", ErrInvalidEffect)
	}
	return nil
}

// admitStepResources charges one Step and its prepared Effects against the
// process budget, net of what its children hold.
func (p *processState) admitStepResources(effects int) error {
	if p.usage.CommittedSteps == math.MaxUint64 || !resourceQuantitiesFit(math.MaxUint64, p.usage.PreparedEffects, uint64(effects)) {
		return ErrCounterExhausted
	}
	if !p.started.Budget.Steps.Allows(p.usage.CommittedSteps, p.allocated.Steps, 1) {
		return ErrResourceLimitExceeded
	}
	if !p.started.Budget.Effects.Allows(p.usage.PreparedEffects, p.allocated.Effects, uint64(effects)) {
		return ErrResourceLimitExceeded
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
	return Result[Payload]{process: p.started.Process, startedAt: p.started.At, finishedAt: p.exitedAt, termination: p.terminal, usage: p.usage}
}

func (p *processState) effectReservations(effects []Effect) uint64 {
	reserved := uint64(len(p.pending)) + uint64(len(effects))
	for _, pending := range p.pending {
		if _, start := pending.effect.operation.(*ChildSpec); start {
			reserved++
		}
	}
	for _, effect := range effects {
		if _, start := effect.operation.(*ChildSpec); start {
			reserved++
		}
	}
	return reserved
}

func (p *processState) admitMessages(limits TreeLimits, consumed uint64, effects []Effect, incoming uint64) error {
	byEffect := p.effectReservations(effects)
	check := func(children uint64) error {
		reserved := children + byEffect
		if !resourceQuantitiesFit(math.MaxUint64, p.usage.AcceptedMessages, reserved, incoming) {
			return ErrCounterExhausted
		}
		if !p.started.Budget.Messages.Allows(p.usage.AcceptedMessages, p.allocated.Messages, reserved, incoming) || !resourceQuantitiesFit(limits.MaxPendingMessages, uint64(p.inbox().Len())-consumed, reserved, incoming) {
			return ErrResourceLimitExceeded
		}
		return nil
	}
	// If even the retained children that already exited would fit, the
	// reservation fits without visiting any siblings on the delivery path.
	if err := check(uint64(len(p.children))); err == nil || len(p.children) == 0 {
		return err
	}
	return check(p.activeChildren())
}
