package interaction

import (
	"context"
	"fmt"
	"slices"

	"github.com/Tangerg/scope/agent/run"
	"github.com/Tangerg/scope/core/chat"
)

// HistoryProjector binds the exact interaction Program whose committed
// dispatches it can interpret. A Project call owns no state from other reads.
type HistoryProjector struct {
	program    run.ProgramRef
	definition *definition
}

func NewHistoryProjector[I, O any](program run.Program[I, O]) (*HistoryProjector, error) {
	definition, err := definitionOf(program)
	if err != nil {
		return nil, err
	}
	return &HistoryProjector{program: program.ProgramRef(), definition: definition}, nil
}

// Project folds one caller-owned history from its Start. Two stores may issue
// identical coordinates for unrelated histories. Only the resulting immutable
// projection may be reused, even if the caller supplies the same Log again.
func (h *HistoryProjector) Project(log run.Log) (*HistoryProjection, error) {
	if h == nil || h.definition == nil {
		return nil, ErrInvalidResult
	}
	if !log.Complete() {
		return nil, fmt.Errorf("%w: projection requires the complete history", ErrInvalidResult)
	}
	fold := historyFold{
		HistoryProjector: h,
		projection:       &HistoryProjection{calls: make(map[run.EffectID]*projectedCall)},
		processes:        make(map[run.ProcessID]*projectedProcess),
		delegates:        make(map[run.ProcessID]*projectedCall),
	}
	if _, err := log.Walk(fold.apply); err != nil {
		return nil, err
	}
	view := fold.projection
	for _, round := range view.rounds {
		if err := round.encode(); err != nil {
			return nil, err
		}
	}
	return view, nil
}

// HistoryProjection is a concurrent, read-only view of the committed tool
// exchanges of one history. It retains no execution or acknowledgment authority.
type HistoryProjection struct {
	rounds    []*RoundResults
	delegates []DelegateAttribution
	// A continuation and its initial Effect point at the same proposed call.
	calls map[run.EffectID]*projectedCall
}

// SettledResults returns the rounds with at least one settled call. Only
// committed intents, in proposal order and with the bound execution policy,
// establish references.
func (h *HistoryProjection) SettledResults() []RoundResults {
	var results []RoundResults
	for _, round := range h.rounds {
		if round.data == nil {
			continue
		}
		if results == nil {
			results = make([]RoundResults, 0, len(h.rounds))
		}
		results = append(results, *round)
	}
	return results
}

// ToolTranscript projects committed, complete tool exchanges for one process.
// Each assistant proposal retains its original part order and provider replay.
func (h *HistoryProjection) ToolTranscript(process run.ProcessID) []chat.Message {
	var messages []chat.Message
	for _, round := range h.rounds {
		if round.ProcessID() != process || !round.Complete() {
			continue
		}
		results := make([]chat.ToolResult, len(round.claims))
		for index, claim := range round.claims {
			results[index] = claim.result.toolResult(*claim.call)
		}
		messages = append(messages, round.proposal.Clone(), chat.NewToolMessage(results...).Clone())
	}
	return messages
}

// DelegateAttributions returns the started delegate children and the proposed
// calls that own them.
func (h *HistoryProjection) DelegateAttributions() []DelegateAttribution {
	return slices.Clone(h.delegates)
}

// ToolAttribution returns the model call proposal a committed Tool Effect or
// a continuation of it executes.
func (h *HistoryProjection) ToolAttribution(effect run.EffectID) (ToolAttribution, bool) {
	call, ok := h.calls[effect]
	if !ok {
		return ToolAttribution{}, false
	}
	return ToolAttribution{
		reference: call.round.claims[call.index].reference, modelEffect: call.round.model,
		modelCallSequence: call.round.sequence, toolCallIndex: call.index, toolCall: call.toolCall(),
	}, true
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

type historyFold struct {
	*HistoryProjector
	projection *HistoryProjection
	processes  map[run.ProcessID]*projectedProcess
	delegates  map[run.ProcessID]*projectedCall
}

type projectedProcess struct {
	requests recordedContext
	pending  map[run.EffectID]projectedDispatch
	current  projectedRound
}

// Only the public results survive the round. Drop the offer at first claim
// and the admitted execution inputs as soon as every call has an Effect.
type projectedRound struct {
	results  *RoundResults
	offer    *chat.Request
	proposal proposal
}

type projectedDispatch struct {
	unknown run.Settlement
	intent  effectEnvelope
	sent    *chat.Request
	offered workingContext
}

// A refused proposal may legitimately appear in history. Its first external
// Effect requires every sibling to have been offered and admitted.
func (p *projectedRound) admitProposal(d *definition) error {
	model := p.offer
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
	for _, call := range p.proposal {
		if !offered[call.Name] {
			return fmt.Errorf("%w: %q was absent from model request %s", ErrInvalidResult, call.Name, p.results.model)
		}
	}
	rejection, err := p.proposal.admit(context.Background(), d, p.results.sequence)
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
	if p.results == nil || len(p.results.claims) >= len(p.proposal) {
		return proposedCall{}, ErrInvalidResult
	}
	if len(p.results.claims) == 0 {
		if err := p.admitProposal(d); err != nil {
			return proposedCall{}, err
		}
		p.offer = nil
	}
	return p.proposal[len(p.results.claims)], nil
}

func (h *historyFold) apply(entry run.Entry, consumed run.Inbox) error {
	if start, ok := entry.Start(); ok && start.Program == h.program {
		h.processes[start.Process] = &projectedProcess{pending: make(map[run.EffectID]projectedDispatch)}
	}
	switch record := entry.Record.(type) {
	case run.Spawned:
		id := record.EffectID()
		if call := h.projection.calls[id]; call != nil {
			h.delegates[record.Process] = call
			h.projection.delegates = append(h.projection.delegates, DelegateAttribution{reference: id, modelCallSequence: call.round.sequence, toolCallIndex: call.index, toolCall: call.toolCall(), processID: record.Process})
		}
	case run.Stepped:
		process := h.processes[record.Process]
		if process == nil {
			return nil
		}
		for intent := range record.Intents() {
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

func (h *historyFold) intended(process *projectedProcess, intent run.EffectIntent, consumed run.Inbox) error {
	if intent.Effect.Target() == run.EffectTargetFramework {
		return h.intendedDelegate(process, intent)
	}
	envelope, err := decodeEffect(intent.Effect.Payload())
	if err != nil {
		return err
	}
	dispatch := projectedDispatch{intent: envelope}
	switch {
	case envelope.ToolCall != nil:
		process.pending[intent.ID] = dispatch
		return h.intendedToolCall(process, intent, *envelope.ToolCall, consumed)
	case envelope.ModelCall != nil:
		process.current = projectedRound{}
		if dispatch.sent, err = process.requests.request(*envelope.ModelCall); err != nil {
			return err
		}
		// A one-time request may omit a portable discovery exchange, so only
		// the retained conversation tells what the model could call.
		dispatch.offered.Messages = process.requests.messages
		if err = dispatch.offered.indexTools(h.definition.tools); err != nil {
			return err
		}
	default:
		if err = process.requests.advance(process.requests.messages, envelope.Preparation.Context); err != nil {
			return err
		}
		dispatch.offered.Messages = process.requests.messages
	}
	process.pending[intent.ID] = dispatch
	return nil
}

func (h *historyFold) intendedToolCall(process *projectedProcess, intent run.EffectIntent, request toolDispatchRequest, consumed run.Inbox) error {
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

func (h *historyFold) intendedDelegate(process *projectedProcess, intent run.EffectIntent) error {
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

func (h *historyFold) claim(current *projectedRound, effect run.EffectID) {
	round := current.results
	index := uint32(len(round.claims))
	round.claims = append(round.claims, roundClaim{reference: effect, call: current.proposal[index].ToolCall})
	h.projection.calls[effect] = &projectedCall{round: round, index: index}
	if len(round.claims) == len(current.proposal) {
		current.proposal = nil
	}
}

func (h *historyFold) settled(settled run.EffectSettled) error {
	process := h.processes[settled.ID.Process]
	if process == nil {
		return nil
	}
	dispatch, found := process.pending[settled.ID]
	if !found {
		// The validated Log pairs each settlement with an earlier intent.
		// Every admitted framework intent already claimed its delegate call.
		failure, _ := settled.Outcome.Failure()
		return h.projection.calls[settled.ID].settle(h.definition, new(rejectedDelegateStartResult(failure)), "")
	}
	op := dispatch.intent.operation()
	if settled.Outcome.Status() == run.SettlementStatusUnknown {
		dispatch.unknown = settled.Outcome
		process.pending[settled.ID] = dispatch
		return h.definition.validateSettlementSize(op, settled.Outcome)
	}
	delete(process.pending, settled.ID)
	envelope, failure, err := h.definition.decodeSettlement(op, settled.Outcome)
	if err != nil {
		return err
	}
	if failure.Valid() {
		return checkModelResolution(dispatch.unknown, failure)
	}
	switch op {
	case operationPrepare:
		sequence := dispatch.intent.Preparation.Sequence
		prepared, preparedErr := process.requests.prepared(settled.ID.Position(), sequence, *envelope.Prepared)
		if preparedErr != nil {
			return preparedErr
		}
		_, preparedErr = prepared.admit(h.definition, modelRequest{sequence: sequence, context: dispatch.offered})
		return preparedErr
	case operationModelCall:
		response := envelope.ModelResult
		proposed, proposalErr := h.definition.tools.propose(response.Message, dispatch.offered.visible)
		if proposalErr != nil {
			return proposalErr
		}
		if len(proposed) == 0 || response.FinishReason != chat.FinishReasonToolCalls {
			return nil
		}
		round := &RoundResults{model: settled.ID, sequence: dispatch.intent.ModelCall.Sequence, count: uint32(len(proposed)), proposal: response.Message}
		process.current = projectedRound{results: round, offer: dispatch.sent, proposal: proposed}
		h.projection.rounds = append(h.projection.rounds, round)
	case operationToolCall:
		call := h.projection.calls[settled.ID]
		result := envelope.ToolResult
		if result.InputRequest != nil {
			call.input = newInputWait(call.round.claims[call.index].reference.Position(), settled.ID.Position(), *result.InputRequest)
			return nil
		}
		return call.settle(h.definition, result.Completion, result.AdvertisementFailure)
	}
	return nil
}

func (h *historyFold) exited(exited run.Exited) error {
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
	if p.input == nil {
		return ErrInvalidResult
	}
	for _, message := range consumed.All {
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
