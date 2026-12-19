package interaction

import (
	"context"
	"fmt"
	"slices"
	"sync"

	"github.com/Tangerg/scope/agent/run"
	"github.com/Tangerg/scope/core/chat"
)

// HistoryProjection reads one interaction Program's settled tool rounds,
// delegate attributions and tool attributions from the complete history that
// run.Runtime.History returns. A checkpoint does not keep settled rounds, so the
// projection folds the caller-owned Log from its Start. It keeps that fold and
// extends it by the entries a later read of the same growing log adds, so a
// Host re-reading after each commit pays for each entry once. A log of another
// tree, or one that does not contain the last projected entry, is folded again
// from its Start. It is safe for concurrent use and owns no acknowledgment,
// execution, persistence or retry policy.
type HistoryProjection struct {
	program    run.ProgramRef
	definition *definition
	mu         sync.Mutex
	projector  *historyProjector
}

// NewHistoryProjection binds a projection to a compiled interaction Program.
// Programs with the same Go types but another definition are rejected.
func NewHistoryProjection[I, O any](program run.Program[I, O]) (*HistoryProjection, error) {
	definition, err := definitionOf(program)
	if err != nil {
		return nil, err
	}
	return &HistoryProjection{program: program.ProgramRef(), definition: definition}, nil
}

// SettledResults returns the rounds with at least one settled call. Only
// committed intents, in proposal order and with the bound execution policy,
// establish references. A claimed call requires an executable
// proposal whose siblings satisfy their bound contracts and were offered in
// the same model request.
func (h *HistoryProjection) SettledResults(log run.Log) ([]RoundResults, error) {
	return project(h, log, func(projection *interactionProjection) ([]RoundResults, error) {
		var result []RoundResults
		for _, round := range projection.rounds {
			snapshot, err := round.snapshot()
			if err != nil {
				return nil, err
			}
			if snapshot.data == nil {
				continue
			}
			if result == nil {
				result = make([]RoundResults, 0, len(projection.rounds))
			}
			result = append(result, snapshot)
		}
		return result, nil
	})
}

// ToolTranscript projects committed, complete tool exchanges for one process.
// Each assistant proposal retains its original part order and provider replay.
func (h *HistoryProjection) ToolTranscript(log run.Log, process run.ProcessID) ([]chat.Message, error) {
	return project(h, log, func(projection *interactionProjection) ([]chat.Message, error) {
		var messages []chat.Message
		for _, round := range projection.rounds {
			if round.ProcessID() != process || !round.Complete() {
				continue
			}
			results := make([]chat.ToolResult, len(round.claims))
			for index, claim := range round.claims {
				results[index] = claim.result.toolResult(*claim.call)
			}
			messages = append(messages, round.proposal.Clone(), chat.NewToolMessage(results...).Clone())
		}
		return messages, nil
	})
}

// DelegateAttributions returns the started delegate children and the proposed
// calls that own them.
func (h *HistoryProjection) DelegateAttributions(log run.Log) ([]DelegateAttribution, error) {
	return project(h, log, func(projection *interactionProjection) ([]DelegateAttribution, error) {
		return slices.Clone(projection.delegates), nil
	})
}

// ToolAttribution returns the model call proposal that a committed Tool
// Effect, or a continuation of it, executes. It reports false for an Effect
// that is not a Tool call of this Program.
func (h *HistoryProjection) ToolAttribution(log run.Log, effect run.EffectID) (ToolAttribution, bool, error) {
	type found struct {
		attribution ToolAttribution
		ok          bool
	}
	result, err := project(h, log, func(projection *interactionProjection) (found, error) {
		call, ok := projection.calls[effect]
		if !ok {
			return found{}, nil
		}
		return found{attribution: ToolAttribution{
			reference: call.round.claims[call.index].reference, modelEffect: call.round.model,
			modelCallSequence: call.round.sequence, toolCallIndex: call.index, toolCall: call.toolCall(),
		}, ok: true}, nil
	})
	return result.attribution, result.ok, err
}

// ToolAttribution identifies the model call proposal a Tool Effect executes.
type ToolAttribution struct {
	reference         run.EffectID
	modelEffect       run.EffectID
	modelCallSequence uint64
	toolCallIndex     uint32
	toolCall          chat.ToolCall
}

// Reference is the Effect that first dispatched the call; a continuation of
// the call shares it.
func (t ToolAttribution) Reference() run.EffectID     { return t.reference }
func (t ToolAttribution) ModelEffectID() run.EffectID { return t.modelEffect }
func (t ToolAttribution) ModelCallSequence() uint64   { return t.modelCallSequence }
func (t ToolAttribution) ToolCallIndex() uint32       { return t.toolCallIndex }
func (t ToolAttribution) ToolCall() chat.ToolCall     { return t.toolCall }

// project reads the projection of log under the lock that serializes folding,
// so read owns no state a later extension changes.
func project[T any](h *HistoryProjection, log run.Log, read func(*interactionProjection) (T, error)) (T, error) {
	var zero T
	if h == nil || h.definition == nil {
		return zero, ErrInvalidResult
	}
	if !log.Complete() {
		return zero, fmt.Errorf("%w: projection requires the complete history", ErrInvalidResult)
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	// Complete histories start at position one. A shorter read or a different
	// root needs a new fold and all of its derived state together.
	if h.projector == nil || h.projector.root != log.Root || h.projector.fold.Head() > run.LSN(len(log.Entries)) {
		h.projector = newHistoryProjector(log.Root, h.program, h.definition)
	}
	if err := h.projector.fold.Advance(log, h.projector.apply); err != nil {
		h.projector = nil
		return zero, err
	}
	return read(&h.projector.projection)
}

type interactionProjection struct {
	rounds    []*RoundResults
	delegates []DelegateAttribution
	// calls resolves every claimed Tool or delegate Effect, continuations
	// included, to its proposed call.
	calls map[run.EffectID]*projectedCall
}

// historyProjector folds one Program's committed history into its tool rounds
// and delegate attributions. Each method owns one record kind, so the rules
// pairing a settlement with its intent have a single home.
type historyProjector struct {
	root       run.ProcessID
	fold       run.Fold
	program    run.ProgramRef
	definition *definition
	projection interactionProjection
	processes  map[run.ProcessID]*projectedProcess
	delegates  map[run.ProcessID]*projectedCall
}

type projectedProcess struct {
	pending map[run.EffectID]projectedDispatch
	current projectedRound
}

// Only the public results survive the round. Drop the offer at first claim
// and the admitted execution inputs as soon as every call has an Effect.
type projectedRound struct {
	results  *RoundResults
	offer    projectedDispatch
	proposal proposal
}

type projectedDispatch struct {
	intent  effectEnvelope
	visible toolNames
}

// A refused proposal may legitimately appear in history. Its first external
// Effect requires every sibling to have been offered and admitted.
func (p *projectedRound) admitProposal(d *definition) error {
	model := p.offer.intent.ModelCall
	if (model.Discovery != nil) != (d.tools.discovery != nil) {
		return fmt.Errorf("%w: request discovery differs from the bound tool manifest", ErrInvalidResult)
	}
	offered := make(toolNames, len(model.Tools))
	for _, item := range model.Tools {
		offered[item.Name] = true
	}
	if model.Discovery != nil {
		for _, deferred := range model.Discovery.Deferred {
			offered[deferred.Name] = true
		}
	}
	for _, call := range p.proposal.calls {
		if !offered[call.Name] {
			return fmt.Errorf("%w: %q was absent from model request %s", ErrInvalidResult, call.Name, p.results.model)
		}
	}
	rejection, err := p.proposal.admit(context.Background(), d, p.results.sequence, p.offer.visible)
	if err != nil {
		return fmt.Errorf("%w: model proposal: %w", ErrInvalidResult, err)
	}
	if rejection != "" {
		return fmt.Errorf("%w: %s", ErrInvalidResult, rejection)
	}
	return nil
}

// Declarations follow proposal order even when their settlements arrive out of order.
func (p *projectedRound) nextCall(d *definition) (proposedCall, error) {
	if p.results == nil || len(p.results.claims) >= len(p.proposal.calls) {
		return proposedCall{}, ErrInvalidResult
	}
	if len(p.results.claims) == 0 {
		if err := p.admitProposal(d); err != nil {
			return proposedCall{}, err
		}
		p.offer = projectedDispatch{}
	}
	return p.proposal.calls[len(p.results.claims)], nil
}

func newHistoryProjector(root run.ProcessID, program run.ProgramRef, definition *definition) *historyProjector {
	return &historyProjector{
		root:       root,
		program:    program,
		definition: definition,
		projection: interactionProjection{calls: make(map[run.EffectID]*projectedCall)},
		processes:  make(map[run.ProcessID]*projectedProcess),
		delegates:  make(map[run.ProcessID]*projectedCall),
	}
}

func (h *historyProjector) apply(entry run.Entry, consumed run.Inbox) error {
	switch record := entry.Record.(type) {
	case run.Started:
		if record.Program == h.program {
			h.processes[record.Process] = &projectedProcess{pending: make(map[run.EffectID]projectedDispatch)}
		}
	case run.Stepped:
		process := h.processes[record.Process]
		if process == nil {
			return nil
		}
		for _, intent := range record.Intents() {
			if err := h.intended(process, intent, consumed); err != nil {
				return err
			}
		}
	case run.EffectSettled:
		return h.settled(record)
	case run.Exited:
		delete(h.processes, record.Process)
		return h.exited(record)
	}
	return nil
}

func (h *historyProjector) intended(process *projectedProcess, intent run.EffectIntent, consumed run.Inbox) error {
	if intent.Effect.Target() == run.EffectTargetFramework {
		return h.intendedDelegate(process, intent)
	}
	envelope, err := decodeEffect(intent.Effect.Payload())
	if err != nil {
		return err
	}
	dispatch := projectedDispatch{intent: envelope}
	if model := envelope.ModelCall; model != nil {
		process.current = projectedRound{}
		dispatch.visible, err = h.definition.tools.visibleTools(model.Request.Messages)
		if err != nil {
			return err
		}
	}
	process.pending[intent.ID] = dispatch
	if envelope.ToolCall != nil {
		return h.intendedToolCall(process, intent, *envelope.ToolCall, consumed)
	}
	return nil
}

func (h *historyProjector) intendedToolCall(process *projectedProcess, intent run.EffectIntent, request toolDispatchRequest, consumed run.Inbox) error {
	if request.Resume != nil {
		previous, found := h.projection.calls[request.Resume.Reference]
		if !found || previous.round != process.current.results || !request.Resume.precedes(intent.ID) {
			return ErrInvalidResult
		}
		if err := previous.resume(intent.Effect, consumed, h.definition.tools); err != nil {
			return err
		}
		h.projection.calls[intent.ID] = previous
		return nil
	}
	expected, err := process.current.nextCall(h.definition)
	if err != nil {
		return err
	}
	if expected.child != nil || *expected.ToolCall != request.Call || !intent.Effect.Policy().Equal(h.definition.tools.effectPolicy(expected.Name)) {
		return ErrInvalidResult
	}
	h.claim(&process.current, intent.ID)
	return nil
}

func (h *historyProjector) intendedDelegate(process *projectedProcess, intent run.EffectIntent) error {
	spec, ok := intent.Effect.ChildStart()
	if !ok {
		return run.ErrInvalidChildStart
	}
	call, err := process.current.nextCall(h.definition)
	if err != nil {
		return err
	}
	if call.child == nil || !call.child.Equal(spec) {
		return fmt.Errorf("%w: delegate intent: %w", ErrInvalidResult, ErrInvalidDelegate)
	}
	h.claim(&process.current, intent.ID)
	return nil
}

func (h *historyProjector) claim(current *projectedRound, effect run.EffectID) {
	round := current.results
	index := uint32(len(round.claims))
	round.claims = append(round.claims, roundClaim{reference: effect, call: current.proposal.calls[index].ToolCall})
	h.projection.calls[effect] = &projectedCall{round: round, index: index}
	if len(round.claims) == len(current.proposal.calls) {
		current.proposal = proposal{}
	}
}

// A settlement carrying a runtime Failure records no outcome of the operation
// itself, so it neither opens a round nor completes a call.
func (h *historyProjector) settled(settled run.EffectSettled) error {
	process := h.processes[settled.ID.Process]
	if process == nil || settled.Failure != nil {
		return nil
	}
	dispatch, found := process.pending[settled.ID]
	if !found {
		// The validated Log pairs each settlement with an earlier intent.
		// Every admitted framework intent already claimed its delegate call.
		return h.settledDelegateStart(settled, h.projection.calls[settled.ID])
	}
	op := dispatch.intent.operation()
	if settled.Outcome.Status() == run.SettlementStatusUnknown {
		return h.definition.validateSettlementSize(op, settled.Outcome)
	}
	delete(process.pending, settled.ID)
	envelope, failure, err := h.definition.decodeSettlement(op, settled.Outcome)
	if err != nil || failure.Valid() {
		return err
	}
	switch op {
	case operationPrepare:
		_, err = dispatch.intent.Preparation.prepared(h.definition, *envelope.Prepared)
		return err
	case operationModelCall:
		response := envelope.ModelResult.Response
		proposed := indexProposal(response.Output.Message)
		if len(proposed.calls) == 0 || !executesToolCalls(response.Output.FinishReason) {
			return nil
		}
		round := &RoundResults{model: settled.ID, sequence: dispatch.intent.ModelCall.ModelCallSequence, count: uint32(len(proposed.calls)), proposal: proposed.message}
		process.current = projectedRound{results: round, offer: dispatch, proposal: proposed}
		h.projection.rounds = append(h.projection.rounds, round)
	case operationToolCall:
		call := h.projection.calls[settled.ID]
		result := envelope.ToolResult
		if result.InputRequest != nil {
			call.input = &inputWait{Effect: settled.ID, Request: *result.InputRequest}
			return nil
		}
		return call.settle(h.definition, result.Completion, result.AdvertisementFailure)
	}
	return nil
}

func (h *historyProjector) settledDelegateStart(settled run.EffectSettled, call *projectedCall) error {
	child, rejection, err := settled.Outcome.ChildStartResult()
	if err != nil {
		return err
	}
	if !child.Valid() {
		return call.settle(h.definition, new(rejectedDelegateStartResult(rejection)), "")
	}
	h.delegates[child] = call
	h.projection.delegates = append(h.projection.delegates, DelegateAttribution{reference: settled.ID, modelCallSequence: call.round.sequence, toolCallIndex: call.index, toolCall: call.toolCall(), processID: child})
	return nil
}

func (h *historyProjector) exited(exited run.Exited) error {
	call, found := h.delegates[exited.Process]
	if !found {
		return nil
	}
	delete(h.delegates, exited.Process)
	result, err := delegateCallResult(exited.Termination)
	if err != nil {
		return err
	}
	return call.settle(h.definition, &result, "")
}

// projectedCall is one proposed call and the question it is waiting on, if any;
// every continuation Effect of the call resolves to the same value.
type projectedCall struct {
	round *RoundResults
	index uint32
	input *inputWait
}

func (p *projectedCall) toolCall() chat.ToolCall { return *p.round.claims[p.index].call }

func (p *projectedCall) settle(definition *definition, result *toolCallResult, advertisementFailure string) error {
	claim := &p.round.claims[p.index]
	if claim.result != nil {
		return ErrInvalidResult
	}
	if err := definition.validateCallResult(p.toolCall().Name, *result, advertisementFailure); err != nil {
		return fmt.Errorf("%w: call %d: %w", ErrInvalidResult, p.index, err)
	}
	claim.result = result
	return nil
}

func (p *projectedCall) resume(effect run.Effect, consumed run.Inbox, tools toolManifest) error {
	for _, message := range consumed {
		signal, ok := message.(run.Signal)
		if !ok {
			continue
		}
		expected, matched, err := p.input.resume(p.toolCall(), p.round.claims[p.index].reference, signal, tools)
		if err != nil {
			return err
		}
		if matched && expected.Equal(effect) {
			p.input = nil
			return nil
		}
	}
	return ErrInvalidResult
}
