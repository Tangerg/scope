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
	root       run.ProcessID
	fold       run.Fold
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
			sealed, err := round.seal()
			if err != nil {
				return nil, err
			}
			if sealed {
				result = append(result, round.clone())
			}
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
				results[index] = claim.result.toolResult(round.calls[index])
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
	if !h.extends(log) {
		h.fold, h.projector = run.Fold{}, nil
	}
	if h.projector == nil {
		h.root, h.projector = log.Root, newHistoryProjector(h.program, h.definition)
	}
	if err := h.fold.Advance(log, h.projector.apply); err != nil {
		h.projector = nil
		return zero, err
	}
	return read(&h.projector.projection)
}

// extends reports whether log continues the history already projected.
func (h *HistoryProjection) extends(log run.Log) bool {
	head := h.fold.Head()
	return h.projector != nil && log.Root == h.root && log.Head() >= head && len(log.Entries) > 0 && log.Entries[0].LSN <= head
}

// decodedDispatch is what later records need from one strictly decoded
// dispatcher Effect.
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
	// calls resolves every claimed Tool or delegate Effect, continuations
	// included, to its proposed call.
	calls map[run.EffectID]*projectedCall
}

// historyProjector folds one Program's committed history into its tool rounds
// and delegate attributions. Each method owns one record kind, so the rules
// pairing a settlement with its intent have a single home.
type historyProjector struct {
	program    run.ProgramRef
	definition *definition
	projection interactionProjection
	// members marks the processes that run this Program; others are skipped.
	members    map[run.ProcessID]bool
	dispatches map[run.EffectID]decodedDispatch
	rounds     map[run.ProcessID]*RoundResults
	delegates  map[run.ProcessID]*projectedCall
}

func newHistoryProjector(program run.ProgramRef, definition *definition) *historyProjector {
	return &historyProjector{
		program:    program,
		definition: definition,
		projection: interactionProjection{calls: make(map[run.EffectID]*projectedCall)},
		members:    make(map[run.ProcessID]bool),
		dispatches: make(map[run.EffectID]decodedDispatch),
		rounds:     make(map[run.ProcessID]*RoundResults),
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
	dispatch, err := decodeDispatch(intent.Effect.Payload(), h.definition.tools)
	if err != nil {
		return err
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
		previous, found := h.projection.calls[request.Resume.Reference]
		if !found || previous.round != h.rounds[intent.ID.Process] || !request.Resume.precedes(intent.ID) {
			return ErrInvalidResult
		}
		if err := previous.resume(intent.Effect, consumed, h.definition.tools); err != nil {
			return err
		}
		h.projection.calls[intent.ID] = previous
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
	h.projection.calls[effect] = &projectedCall{round: round, index: index}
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
		return h.settledDelegateStart(settled, h.projection.calls[settled.ID])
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
		_, err = intent.Preparation.prepared(h.definition, *envelope.Prepared)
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
