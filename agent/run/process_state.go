package run

import (
	"fmt"
	"maps"
	"math"
	"slices"
	"strings"
	"time"
)

type processState struct {
	done     chan struct{}
	queued   bool
	started  Started
	inbox    Inbox
	receipts map[SignalID]SignalReceipt
	// childStarts keeps every key this process has started, even after reaping, so
	// a key never names a second child. The LSN of each child's Started record
	// bounds the history read that answers for the subtree once it is reaped.
	childStarts map[ChildKey]LSN
	children    map[ChildKey]*processState
	waits       map[WaitKey]WaitCheckpoint
	pending     map[EffectID]PendingCheckpoint
	usage       Usage
	allocated   Allocation
	paused      bool
	yielded     bool
	terminal    Termination
	exitedAt    time.Time
	execution   Execution
	program     Program[Payload, Payload]
}

func newProcessState(started Started) *processState {
	return &processState{done: make(chan struct{}), started: started, receipts: make(map[SignalID]SignalReceipt), childStarts: make(map[ChildKey]LSN), waits: make(map[WaitKey]WaitCheckpoint), pending: make(map[EffectID]PendingCheckpoint)}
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

// admitControl is the one rule deciding whether p accepts a control. Host
// commands apply it before append and the fold applies it again, so an exited
// process answers every command with ErrProcessFinished.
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
		if !pending.unknown() {
			return false
		}
	}
	return true
}

func (p *processState) ready() bool {
	return !p.terminal.Valid() && !p.paused && !p.yielded
}

// admissible is the one rule deciding whether p accepts a new Signal. Live
// admission applies it before append; the fold applies it again to every
// committed SignalAdmitted, so a log can never hold a Signal it would refuse.
func (p *processState) admissible(signal Signal) error {
	if p.terminal.Valid() {
		return ErrProcessFinished
	}
	if signal.Wait.Valid() {
		wait, ok := p.waits[signal.Wait]
		if !ok || !wait.Pending {
			return ErrSignalRejected
		}
		return wait.Wait.Admits(signal.Payload)
	}
	// Replay folds records before recovery binds the Program, which then
	// validates every retained unaddressed Signal itself.
	if !p.program.Valid() {
		return nil
	}
	return p.program.descriptor.ValidateSignal(signal.Payload)
}

func (p *processState) admit(signal Signal, limits TreeLimits) error {
	if err := p.admitMessages(limits, 0, nil, 1); err != nil {
		return err
	}
	if !signal.Valid() {
		return ErrSignalRejected
	}
	digest := signal.digest()
	if receipt, ok := p.receipts[signal.ID]; ok {
		if receipt.Digest == digest {
			return ErrInvalidLog
		}
		return ErrSignalConflict
	}
	if err := p.admissible(signal); err != nil {
		return err
	}
	if signal.Wait.Valid() {
		wait := p.waits[signal.Wait]
		wait.Pending = false
		p.waits[signal.Wait] = wait
	}
	p.receipts[signal.ID] = SignalReceipt{ID: signal.ID, Wait: signal.Wait, Digest: digest}
	p.inbox = append(p.inbox, signal)
	p.yielded = false
	return nil
}

func (p *processState) advance(stepped Stepped, limits TreeLimits) (Inbox, error) {
	if stepped.Step != p.usage.CommittedSteps+1 || p.terminal.Valid() {
		return nil, ErrInvalidLog
	}
	transition := stepped.Transition
	if err := p.admitTransition(transition, limits, stepped.Delivered); err != nil {
		return nil, err
	}
	p.yielded = transition.kind == TransitionKindYield && int(stepped.Delivered) == len(p.inbox)
	consumed := p.inbox[:transition.consumed:transition.consumed]
	p.inbox = slices.Clone(p.inbox[transition.consumed:])
	p.withdrawWaits()
	for _, wait := range transition.waits {
		captured, exists := p.waits[wait.Key]
		if !exists {
			captured.Wait = wait
		}
		captured.Pending = !p.answered(wait.Key)
		p.waits[wait.Key] = captured
	}
	for _, intent := range stepped.Intents() {
		p.pending[intent.ID] = PendingCheckpoint{Intent: intent}
	}
	switch transition.kind {
	case TransitionKindComplete:
		p.terminate(Termination{output: transition.output})
	case TransitionKindFail:
		p.terminate(Termination{failure: transition.failure})
	}
	return consumed, nil
}

// failExecution records a Step the runtime rejected; the process then drains
// its children and pending Effects before it can exit.
func (p *processState) failExecution(failure Failure) error {
	if p.terminal.Valid() {
		return ErrInvalidLog
	}
	p.terminate(Termination{failure: failure})
	p.execution = nil
	return nil
}

func (p *processState) terminate(termination Termination) {
	p.terminal = termination
	p.withdrawWaits()
	p.paused, p.yielded = false, false
}

func (p *processState) withdrawWaits() {
	for key, wait := range p.waits {
		wait.Pending = false
		p.waits[key] = wait
	}
}

// settleable is the one rule deciding whether a settlement of id may be
// recorded. Host commands apply it before append and the fold applies it
// again, so no log can settle an Effect after its process exited.
func (p *processState) settleable(id EffectID) (PendingCheckpoint, error) {
	if p.exited() {
		return PendingCheckpoint{}, ErrProcessFinished
	}
	pending, ok := p.pending[id]
	if !ok {
		return PendingCheckpoint{}, ErrEffectNotPending
	}
	return pending, nil
}

func (p *processState) settle(pending PendingCheckpoint, settled EffectSettled) {
	if settled.Outcome.Status() == SettlementStatusUnknown {
		pending.Outcome = &settled.Outcome
		pending.Failure = settled.Failure
		p.pending[settled.ID] = pending
		return
	}
	delete(p.pending, settled.ID)
	p.inbox = append(p.inbox, Completion{Effect: settled.ID, Outcome: settled.Outcome})
	p.yielded = false
}

// authorizesChild reports whether a pending child start declares exactly spec.
func (p *processState) authorizesChild(spec ChildSpec) bool {
	for _, pending := range p.pending {
		if start := pending.Intent.Effect.start; start != nil && start.Equal(spec) {
			return true
		}
	}
	return false
}

// startedChildren counts every child this process has started, reaped or not,
// because each one permanently claimed a key.
func (p *processState) startedChildren() uint64 { return uint64(len(p.childStarts)) }

func (p *processState) adopted(key ChildKey) bool {
	_, adopted := p.childStarts[key]
	return adopted
}

// childDebit is the static half of child admission: what p grants a child with
// these terms. Live admission and checkpoint restoration both apply it, so a
// restored tree can never hold a grant admission would have refused.
func (p *processState) childDebit(spec ChildSpec) (Allocation, error) {
	if spec.ProgramRef.Build() != p.started.Program.Build() {
		return Allocation{}, ErrInvalidProgram
	}
	if !p.started.Capabilities.Allows(spec.Capabilities) {
		return Allocation{}, ErrResourceLimitExceeded
	}
	debit, allowed := p.started.Budget.allocation(spec.Budget)
	if !allowed {
		return Allocation{}, ErrResourceLimitExceeded
	}
	return debit, nil
}

// adopt debits the child's grant and claims its key for this parent's
// lifetime; a key never names a second child, even after the first is reaped.
func (p *processState) adopt(child *processState, debit Allocation, started LSN) error {
	allocated, ok := p.allocated.add(debit)
	if !ok {
		return ErrCounterExhausted
	}
	p.allocated = allocated
	key, _ := child.started.Process.Key()
	p.childStarts[key] = started
	p.retain(key, child)
	return nil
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

// restoredConsistently reports whether checkpointed accounting covers what p
// has granted its children and still fits the tree's limits.
func (p *processState) restoredConsistently(limits TreeLimits) bool {
	var granted Allocation
	for key, child := range p.children {
		if !p.adopted(key) {
			return false
		}
		debit, err := p.childDebit(child.started.childSpec())
		if err != nil {
			return false
		}
		var fits bool
		if granted, fits = granted.add(debit); !fits {
			return false
		}
	}
	if !p.allocated.covers(granted) || !limits.admitsChildren(p.startedChildren(), p.activeChildren()) || p.admitMessages(limits, 0, nil, 0) != nil {
		return false
	}
	return !p.exited() || p.drained()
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
	return p.materialize(state), nil
}

func (p *processState) materialize(state ExecutionState) ProcessCheckpoint {
	value := ProcessCheckpoint{Started: p.started, State: state, Inbox: slices.Clone(p.inbox), Usage: p.usage, Allocated: p.allocated, Paused: p.paused, Yielded: p.yielded}
	if p.terminal.Valid() {
		terminal := p.terminal
		value.Terminal = &terminal
	}
	if p.exited() {
		value.ExitedAt = new(p.exitedAt)
	}
	value.Receipts = slices.SortedFunc(maps.Values(p.receipts), func(a, b SignalReceipt) int { return strings.Compare(a.ID.String(), b.ID.String()) })
	for _, key := range slices.SortedFunc(maps.Keys(p.childStarts), func(a, b ChildKey) int { return strings.Compare(a.String(), b.String()) }) {
		value.Children = append(value.Children, StartedChild{Key: key, Started: p.childStarts[key]})
	}
	value.Waits = p.orderedWaits()
	value.Pending = p.orderedPending()
	return value
}

// The orderings below are the one canonical order of each set, shared by
// checkpoints, inspection and recovery so their output never depends on map
// iteration.
func (p *processState) orderedWaits() []WaitCheckpoint {
	return slices.SortedFunc(maps.Values(p.waits), func(a, b WaitCheckpoint) int { return strings.Compare(a.Wait.Key.String(), b.Wait.Key.String()) })
}

func (p *processState) pendingWaits() []Wait {
	var waits []Wait
	for _, wait := range p.orderedWaits() {
		if wait.Pending {
			waits = append(waits, wait.Wait)
		}
	}
	return waits
}

func (p *processState) orderedPending() []PendingCheckpoint {
	return slices.SortedFunc(maps.Values(p.pending), func(a, b PendingCheckpoint) int { return a.Intent.ID.Compare(b.Intent.ID) })
}

// admitTransition is the one rule deciding whether p may commit transition
// after delivered messages. Live commits apply it before append and the fold
// applies it again, so a log can never hold a Step the Runtime would refuse.
func (p *processState) admitTransition(transition Transition, limits TreeLimits, delivered uint32) error {
	if !transition.Valid() || transition.consumed > delivered || int(delivered) > len(p.inbox) {
		return ErrInvalidTransition
	}
	if err := p.admitStepResources(len(transition.effects)); err != nil {
		return err
	}
	if err := p.admitMessages(limits, uint64(transition.consumed), transition.effects, 0); err != nil {
		return err
	}
	if transition.kind == TransitionKindYield && len(transition.effects) == 0 && len(transition.waits) == 0 && p.activeChildren() == 0 && len(p.pending) == 0 && len(p.inbox) == int(delivered) {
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
	for _, wait := range waits {
		if captured, exists := p.waits[wait.Key]; exists && !captured.Wait.equal(wait) {
			return fmt.Errorf("%w: wait key cannot change its contract", ErrInvalidTransition)
		}
		if p.answered(wait.Key) && !p.answerAfter(wait.Key, delivered) {
			return fmt.Errorf("%w: answered wait key cannot be reused", ErrInvalidTransition)
		}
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
		if pending.Intent.Effect.start != nil {
			reserved++
		}
	}
	for _, effect := range effects {
		if effect.start != nil {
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
		if !p.started.Budget.Messages.Allows(p.usage.AcceptedMessages, p.allocated.Messages, reserved, incoming) || !resourceQuantitiesFit(limits.MaxPendingMessages, uint64(len(p.inbox))-consumed, reserved, incoming) {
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

func (p *processState) answered(wait WaitKey) bool {
	for _, receipt := range p.receipts {
		if receipt.Wait == wait {
			return true
		}
	}
	return false
}

func (p *processState) answerAfter(wait WaitKey, delivered uint32) bool {
	for _, message := range p.inbox[delivered:] {
		if signal, ok := message.(Signal); ok && signal.Wait == wait {
			return true
		}
	}
	return false
}
