package interaction

import (
	"context"
	"fmt"
	"sync"

	"github.com/Tangerg/scope/agent/run"
	"github.com/Tangerg/scope/core/chat"
)

// HistoryProjection reads one interaction Program's settled tool rounds and
// delegate attributions from the complete history that run.Runtime.History
// returns. A checkpoint does not keep settled rounds, so every read validates
// and folds the whole caller-owned Log, exactly as the first read did.
//
// Strictly decoding committed model requests dominates that fold and grows with
// the conversation, so the projection remembers what each dispatcher Effect of
// its latest successfully projected history decoded to, keyed by EffectID and
// its exact canonical payload. A host re-reading a growing history after each
// commit therefore decodes every committed request once. The projection retains
// those payloads until its next successful read. It is safe for concurrent use
// and owns no acknowledgment, execution, persistence or retry policy.
type HistoryProjection struct {
	program    run.ProgramRef
	definition *definition
	mu         sync.Mutex
	dispatches map[run.EffectID]decodedDispatch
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
	projection, err := h.project(log)
	if err != nil {
		return nil, err
	}
	var result []RoundResults
	for _, round := range projection.rounds {
		sealed, err := round.seal()
		if err != nil {
			return nil, err
		}
		if sealed {
			result = append(result, *round)
		}
	}
	return result, nil
}

// ToolTranscript projects committed, complete tool exchanges for one process.
// Each assistant proposal retains its original part order and provider replay.
func (h *HistoryProjection) ToolTranscript(log run.Log, process run.ProcessID) ([]chat.Message, error) {
	projection, err := h.project(log)
	if err != nil {
		return nil, err
	}
	var messages []chat.Message
	for _, round := range projection.rounds {
		if round.ProcessID() != process || !round.Complete() {
			continue
		}
		results := make([]chat.ToolResult, len(round.claims))
		for index, claim := range round.claims {
			results[index] = claim.result.toolResult(round.calls[index])
		}
		// Each read decodes fresh settlements. Their messages belong to this caller.
		messages = append(messages, *round.proposal, chat.NewToolMessage(results...))
	}
	return messages, nil
}

// DelegateAttributions returns the started delegate children and the proposed
// calls that own them.
func (h *HistoryProjection) DelegateAttributions(log run.Log) ([]DelegateAttribution, error) {
	projection, err := h.project(log)
	if err != nil {
		return nil, err
	}
	return projection.delegates, nil
}

func (h *HistoryProjection) project(log run.Log) (interactionProjection, error) {
	if h == nil || h.definition == nil {
		return interactionProjection{}, ErrInvalidResult
	}
	if !log.Complete() {
		return interactionProjection{}, fmt.Errorf("%w: projection requires the complete history", ErrInvalidResult)
	}
	h.mu.Lock()
	decoded := h.dispatches
	h.mu.Unlock()
	projector := newHistoryProjector(h.program, h.definition, decoded)
	if _, err := log.Walk(projector.apply); err != nil {
		return interactionProjection{}, err
	}
	// Published maps are never mutated, so a concurrent read may still use the
	// previous one; either is a correct cache of the same pure decoding.
	h.mu.Lock()
	h.dispatches = projector.dispatches
	h.mu.Unlock()
	return projector.projection, nil
}

// decodedDispatch is what later records need from one strictly decoded dispatcher
// Effect. Decoding depends only on the canonical payload, so the same Effect
// with identical payload bytes reuses its decoding instead of decoding again.
type decodedDispatch struct {
	payload           run.Payload
	operation         operation
	modelCallSequence uint64
	offeredToolNames  toolNames
	visibleNames      toolNames
	native            bool
	toolCall          toolDispatchRequest
}

func decodeDispatch(payload run.Payload, tools toolManifest) (decodedDispatch, error) {
	envelope, err := decodeEffect(payload)
	if err != nil {
		return decodedDispatch{}, err
	}
	dispatch := decodedDispatch{payload: payload, operation: envelope.operation()}
	switch dispatch.operation {
	case operationModelCall:
		dispatch.modelCallSequence = envelope.ModelCall.ModelCallSequence
		dispatch.visibleNames, err = tools.visibleTools(envelope.ModelCall.Request.Messages)
		if err != nil {
			return decodedDispatch{}, err
		}
		dispatch.offeredToolNames = make(toolNames, len(envelope.ModelCall.Tools))
		for _, offered := range envelope.ModelCall.Tools {
			dispatch.offeredToolNames[offered.Name] = true
		}
		if discovery := envelope.ModelCall.Discovery; discovery != nil {
			dispatch.native = true
			for _, deferred := range discovery.Deferred {
				dispatch.offeredToolNames[deferred.Name] = true
			}
		}
	case operationToolCall:
		dispatch.toolCall = *envelope.ToolCall
	}
	return dispatch, nil
}

type interactionProjection struct {
	rounds    []*RoundResults
	delegates []DelegateAttribution
}

// historyProjector folds one Program's committed history into its tool rounds
// and delegate attributions. Each method owns one record kind, so the rules
// pairing a settlement with its intent have a single home.
type historyProjector struct {
	program    run.ProgramRef
	definition *definition
	projection interactionProjection
	// members marks the processes that run this Program; others are skipped.
	members map[run.ProcessID]bool
	// decoded is the previous read's cache; dispatches holds only this history's facts.
	decoded    map[run.EffectID]decodedDispatch
	dispatches map[run.EffectID]decodedDispatch
	rounds     map[run.ProcessID]*RoundResults
	calls      map[run.EffectID]*projectedCall
	delegates  map[run.ProcessID]*projectedCall
}

func newHistoryProjector(program run.ProgramRef, definition *definition, decoded map[run.EffectID]decodedDispatch) *historyProjector {
	return &historyProjector{
		program:    program,
		definition: definition,
		members:    make(map[run.ProcessID]bool),
		decoded:    decoded,
		dispatches: make(map[run.EffectID]decodedDispatch, len(decoded)),
		rounds:     make(map[run.ProcessID]*RoundResults),
		calls:      make(map[run.EffectID]*projectedCall),
		delegates:  make(map[run.ProcessID]*projectedCall),
	}
}

func (h *historyProjector) apply(entry run.Entry, consumed run.Inbox) error {
	switch record := entry.Record.(type) {
	case run.Started:
		h.members[record.Process] = record.Program == h.program
		return nil
	case run.Stepped:
		for _, intent := range record.Intents() {
			if err := h.intended(intent, consumed); err != nil {
				return err
			}
		}
		return nil
	case run.EffectSettled:
		return h.settled(record)
	case run.Exited:
		return h.exited(record)
	default:
		return nil
	}
}

func (h *historyProjector) intended(intent run.EffectIntent, consumed run.Inbox) error {
	if !h.members[intent.ID.Process] {
		return nil
	}
	if intent.Effect.Target() == run.EffectTargetDispatcher {
		return h.intendedDispatch(intent, consumed)
	}
	return h.intendedDelegate(intent)
}

func (h *historyProjector) intendedDispatch(intent run.EffectIntent, consumed run.Inbox) error {
	payload := intent.Effect.Payload()
	dispatch, known := h.decoded[intent.ID]
	if !known || !dispatch.payload.Equal(payload) {
		var err error
		if dispatch, err = decodeDispatch(payload, h.definition.tools); err != nil {
			return err
		}
	}
	h.dispatches[intent.ID] = dispatch
	switch dispatch.operation {
	case operationModelCall:
		delete(h.rounds, intent.ID.Process)
	case operationToolCall:
		return h.intendedToolCall(intent, dispatch.toolCall, consumed)
	}
	return nil
}

func (h *historyProjector) intendedToolCall(intent run.EffectIntent, request toolDispatchRequest, consumed run.Inbox) error {
	if _, bound := h.definition.tools.entries[request.Call.Name]; !bound {
		return fmt.Errorf("%w: dispatcher intent for unbound Tool %q", ErrInvalidResult, request.Call.Name)
	}
	if request.Resume != nil {
		previous, found := h.calls[request.Resume.Reference]
		if !found || previous.round != h.rounds[intent.ID.Process] || !request.Resume.precedes(intent.ID) {
			return ErrInvalidResult
		}
		if err := previous.resume(intent.Effect, consumed, h.definition.tools); err != nil {
			return err
		}
		h.calls[intent.ID] = previous
		return nil
	}
	round := h.rounds[intent.ID.Process]
	expected, found := round.nextCall()
	if !found || expected != request.Call || !intent.Effect.Policy().Equal(h.definition.tools.effectPolicy(expected.Name)) {
		return ErrInvalidResult
	}
	return h.claim(round, intent.ID)
}

func (h *historyProjector) intendedDelegate(intent run.EffectIntent) error {
	spec, ok := intent.Effect.ChildStart()
	if !ok {
		return run.ErrInvalidChildStart
	}
	round := h.rounds[intent.ID.Process]
	call, found := round.nextCall()
	if !found {
		return ErrInvalidResult
	}
	delegate, declared := h.definition.delegate(call.Name)
	if !declared {
		return ErrInvalidResult
	}
	if err := delegate.validateChild(spec, round.sequence, call); err != nil {
		return fmt.Errorf("%w: delegate intent: %w", ErrInvalidResult, err)
	}
	return h.claim(round, intent.ID)
}

func (h *historyProjector) claim(round *RoundResults, effect run.EffectID) error {
	// A refused proposal may legitimately appear in history. Its first external
	// Effect is what requires admission of every sibling against the actual request.
	if len(round.claims) == 0 {
		dispatch := h.dispatches[round.model]
		offered := dispatch.offeredToolNames
		for _, call := range round.calls {
			if !offered[call.Name] {
				return fmt.Errorf("%w: %q was absent from model request %s", ErrInvalidResult, call.Name, round.model)
			}
		}
		if dispatch.native != (h.definition.tools.discovery != nil) {
			return fmt.Errorf("%w: request discovery differs from the bound tool manifest", ErrInvalidResult)
		}
		rejection, err := h.definition.admitOrderedProposal(context.Background(), round.proposal, dispatch.visibleNames)
		if err != nil {
			return fmt.Errorf("%w: model proposal: %w", ErrInvalidResult, err)
		}
		if rejection != "" {
			return fmt.Errorf("%w: %s", ErrInvalidResult, rejection)
		}
	}
	index := uint32(len(round.claims))
	round.claims = append(round.claims, roundClaim{reference: effect})
	h.calls[effect] = &projectedCall{round: round, index: index}
	return nil
}

// A settlement carrying a runtime Failure records no outcome of the operation
// itself, so it neither opens a round nor completes a call.
func (h *historyProjector) settled(settled run.EffectSettled) error {
	if !h.members[settled.ID.Process] || settled.Failure != nil {
		return nil
	}
	dispatch, found := h.dispatches[settled.ID]
	if !found {
		// The validated Log pairs each settlement with an earlier intent.
		// Every admitted framework intent already claimed its delegate call.
		return h.settledDelegateStart(settled, h.calls[settled.ID])
	}
	if settled.Outcome.Status() == run.SettlementStatusUnknown {
		return h.definition.validateSettlementSize(dispatch.operation, settled.Outcome)
	}
	envelope, failure, err := h.definition.decodeSettlement(dispatch.operation, settled.Outcome)
	if err != nil || failure.Valid() {
		return err
	}
	switch dispatch.operation {
	case operationPrepare:
		intent, err := decodeEffect(dispatch.payload)
		if err != nil {
			return err
		}
		_, err = intent.Preparation.withMessages(h.definition, envelope.Prepared.Messages)
		return err
	case operationModelCall:
		response := envelope.ModelResult.Response
		calls := proposedCalls(response)
		if len(calls) == 0 || !executesToolCalls(response.Output.FinishReason) {
			return nil
		}
		round := &RoundResults{model: settled.ID, sequence: dispatch.modelCallSequence, calls: calls, proposal: response.Output.Message}
		h.rounds[settled.ID.Process] = round
		h.projection.rounds = append(h.projection.rounds, round)
	case operationToolCall:
		call := h.calls[settled.ID]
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

func (p *projectedCall) toolCall() chat.ToolCall { return p.round.calls[p.index] }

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
