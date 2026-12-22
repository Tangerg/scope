package interaction

import (
	"fmt"
	"slices"

	"github.com/Tangerg/scope/agent/run"
	"github.com/Tangerg/scope/core/chat"
)

// HistoryProjection is a concurrent, read-only view of what the Interactions
// of one history committed: each model request, the settled tool exchanges and
// the delegated children. It retains no execution or acknowledgment authority.
type HistoryProjection struct {
	requests  map[run.EffectID]*chat.Request
	rounds    []*RoundResults
	delegates []DelegateAttribution
	// A continuation and its initial Effect point at the same proposed call.
	calls map[run.EffectID]projectedCall
}

// ProjectHistory reads the complete history of one tree and projects the
// processes that run the given Interaction Programs. A dispatch records only
// what the log does not hold yet, so this needs the history from its Start.
// It reads committed facts and never judges them: [run.Runtime.Restorable]
// proves that a Program wrote a log.
func ProjectHistory(log run.Log, interactions ...run.ProgramRef) (*HistoryProjection, error) {
	if !log.Complete() {
		return nil, fmt.Errorf("%w: a projection requires the complete history", ErrInvalidProtocol)
	}
	fold := historyFold{
		interactions: interactions,
		view:         &HistoryProjection{requests: make(map[run.EffectID]*chat.Request), calls: make(map[run.EffectID]projectedCall)},
		processes:    make(map[run.ProcessID]*recordedProcess),
		starts:       make(map[run.EffectID]run.Payload),
		delegates:    make(map[run.ProcessID]projectedCall),
	}
	if _, err := log.Walk(fold.apply); err != nil {
		return nil, err
	}
	return fold.view, nil
}

// ModelRequest returns the request a committed model call Effect sent. The
// requests of one projection share their values; clone one before changing it.
func (h *HistoryProjection) ModelRequest(effect run.EffectID) (*chat.Request, bool) {
	request, found := h.requests[effect]
	return request, found
}

// SettledResults returns the rounds with at least one settled call. Only
// committed intents, in proposal order, establish references.
func (h *HistoryProjection) SettledResults() []RoundResults {
	var results []RoundResults
	for _, round := range h.rounds {
		if round.settled() {
			results = append(results, *round)
		}
	}
	return results
}

// ToolTranscript projects committed, complete tool exchanges for one process.
// Each assistant proposal retains its original part order and provider replay.
func (h *HistoryProjection) ToolTranscript(process run.ProcessID) []chat.Message {
	var messages []chat.Message
	for _, round := range h.rounds {
		if round.ProcessID() == process && round.Complete() {
			messages = append(messages, round.proposal.Clone(), round.toolMessage().Clone())
		}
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
		reference: call.reference(), modelEffect: call.round.model,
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

// projectedCall addresses one proposed call. Every continuation Effect of the
// call resolves to the same address.
type projectedCall struct {
	round *RoundResults
	index uint32
}

func (p projectedCall) reference() run.EffectID       { return p.round.calls[p.index].reference }
func (p projectedCall) toolCall() chat.ToolCall       { return p.round.calls[p.index].ToolCall }
func (p projectedCall) settle(result *toolCallResult) { p.round.calls[p.index].result = result }

type historyFold struct {
	interactions []run.ProgramRef
	view         *HistoryProjection
	processes    map[run.ProcessID]*recordedProcess
	// starts holds the input of each declared child until its start settles.
	starts    map[run.EffectID]run.Payload
	delegates map[run.ProcessID]projectedCall
}

func (h *historyFold) apply(entry run.Entry, consumed run.Inbox) error {
	switch record := entry.Record.(type) {
	case run.Started:
		return h.started(record.Process, record.Program, record.Input)
	case run.Spawned:
		id := record.EffectID()
		input := h.starts[id]
		delete(h.starts, id)
		if call, found := h.view.calls[id]; found {
			h.delegates[record.Process] = call
			h.view.delegates = append(h.view.delegates, DelegateAttribution{reference: id, modelCallSequence: call.round.sequence, toolCallIndex: call.index, toolCall: call.toolCall(), processID: record.Process})
		}
		return h.started(record.Process, record.Program, input)
	case run.Stepped:
		return h.stepped(record, consumed)
	case run.EffectSettled:
		return h.settled(record)
	case run.Exited:
		delete(h.processes, record.Process)
		return h.exited(record)
	}
	return nil
}

func (h *historyFold) started(id run.ProcessID, program run.ProgramRef, input run.Payload) error {
	if !slices.Contains(h.interactions, program) {
		return nil
	}
	decoded, err := input.Decode[Input]()
	if err != nil {
		return fmt.Errorf("%w: input of %s: %w", ErrInvalidProtocol, id, err)
	}
	h.processes[id] = &recordedProcess{messages: decoded.Messages}
	return nil
}

func (h *historyFold) stepped(record run.Stepped, consumed run.Inbox) error {
	process := h.processes[record.Process]
	if process != nil {
		for _, message := range consumed.All {
			signal, ok := message.(run.Signal)
			if !ok || signal.Wait().Valid() {
				continue
			}
			if err := process.steer.collect(signal); err != nil {
				return err
			}
		}
	}
	for intent := range record.Intents() {
		spec, start := intent.Effect.ChildStart()
		if start {
			h.starts[intent.ID] = spec.Input
		}
		if process == nil {
			continue
		}
		var err error
		if start {
			err = h.claim(process, intent.ID, func(call chat.ToolCall) bool {
				key, keyErr := DelegateChildKey(process.round.sequence, call)
				return keyErr == nil && key == spec.Key
			})
		} else {
			err = h.dispatched(process, intent)
		}
		if err != nil {
			return fmt.Errorf("effect %s: %w", intent.ID, err)
		}
	}
	return nil
}

func (h *historyFold) dispatched(process *recordedProcess, intent run.EffectIntent) error {
	envelope, err := decodeEffect(intent.Effect.Payload())
	if err != nil {
		return err
	}
	switch {
	case envelope.Preparation != nil:
		return process.prepare(intent.ID, *envelope.Preparation)
	case envelope.ModelCall != nil:
		request, requestErr := process.request(*envelope.ModelCall)
		h.view.requests[intent.ID] = request
		return requestErr
	case envelope.ToolCall.Resume != nil:
		call, found := h.view.calls[envelope.ToolCall.Resume.Reference]
		if !found {
			return fmt.Errorf("%w: a continuation of no recorded call", ErrInvalidProtocol)
		}
		h.view.calls[intent.ID] = call
		return nil
	default:
		return h.claim(process, intent.ID, func(call chat.ToolCall) bool { return call == envelope.ToolCall.Call })
	}
}

// claim gives an Effect the next proposed call. Calls start in proposal order
// even when their settlements arrive out of order.
func (h *historyFold) claim(process *recordedProcess, effect run.EffectID, executes func(chat.ToolCall) bool) error {
	if process.round == nil {
		return fmt.Errorf("%w: a call without a proposal", ErrInvalidProtocol)
	}
	calls := process.round.calls
	index := slices.IndexFunc(calls, func(call roundCall) bool { return !call.reference.Valid() })
	if index < 0 || !executes(calls[index].ToolCall) {
		return fmt.Errorf("%w: a call its model response did not propose", ErrInvalidProtocol)
	}
	calls[index].reference = effect
	h.view.calls[effect] = projectedCall{round: process.round, index: uint32(index)}
	return nil
}

func (h *historyFold) settled(settled run.EffectSettled) error {
	call, called := h.view.calls[settled.ID]
	if _, start := h.starts[settled.ID]; start {
		delete(h.starts, settled.ID)
		if failure, failed := settled.Outcome.Failure(); called && failed {
			call.settle(new(rejectedDelegateStartResult(failure)))
		}
		return nil
	}
	process := h.processes[settled.ID.Process]
	if process == nil || settled.Outcome.Status() != run.SettlementStatusSucceeded {
		return nil
	}
	op := operationPrepare
	if called {
		op = operationToolCall
	} else if h.view.requests[settled.ID] != nil {
		op = operationModelCall
	}
	result, err := op.readResult(settled.Outcome.Payload())
	if err != nil {
		return fmt.Errorf("settlement of %s: %w", settled.ID, err)
	}
	switch op {
	case operationPrepare:
		return process.accept(*result.Prepared)
	case operationModelCall:
		if round := process.respond(settled.ID, result.ModelResult); round != nil {
			h.view.rounds = append(h.view.rounds, round)
		}
	case operationToolCall:
		if result.ToolResult.Completion != nil {
			call.settle(result.ToolResult.Completion)
		}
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
	call.settle(&result)
	return nil
}

// recordedProcess folds one Interaction into the conversation its log
// establishes, the base every dispatch records its change against.
type recordedProcess struct {
	messages []chat.Message
	offering *offering
	sequence uint64
	steer    steerBatch
	round    *RoundResults
	// Only the next dispatch can use a settled preparation. Steering may discard
	// it, and then that dispatch starts from the conversation it was offered.
	preparing run.EffectID
	prepared  *PreparedContext
}

// advance adds the results and steering recorded since the latest dispatch,
// then applies the change of the next one.
func (r *recordedProcess) advance(sequence uint64, change contextChange, accepted *PreparedContext) error {
	base := r.messages
	if round := r.round; round != nil && round.calls[0].reference.Valid() {
		if !round.Complete() {
			return fmt.Errorf("%w: a dispatch before its tool round settled", ErrInvalidProtocol)
		}
		base = append(base, round.toolMessage())
	}
	base = append(base, r.steer.Messages...)
	if accepted != nil && accepted.Messages != nil {
		base = accepted.Messages
	}
	messages, err := change.apply(base)
	if err != nil {
		return err
	}
	if change.Offering != nil {
		r.offering = change.Offering
	}
	if r.offering == nil {
		return fmt.Errorf("%w: the first dispatch records no offering", ErrInvalidProtocol)
	}
	*r = recordedProcess{messages: messages, offering: r.offering, sequence: sequence}
	return nil
}

func (r *recordedProcess) prepare(effect run.EffectID, dispatch preparationDispatch) error {
	err := r.advance(dispatch.Sequence, dispatch.Context, nil)
	r.preparing = effect
	return err
}

func (r *recordedProcess) accept(record preparedRecord) error {
	prepared, err := record.resolve(r.messages)
	if err != nil {
		return err
	}
	r.prepared = &prepared
	return nil
}

// request advances to a model call and returns the request it sent.
func (r *recordedProcess) request(call modelDispatch) (*chat.Request, error) {
	var accepted *PreparedContext
	if call.PreparedBy.Valid() {
		accepted = r.prepared
		if accepted == nil || call.PreparedBy != r.preparing.Position() || call.Sequence != r.sequence || !r.steer.empty() {
			return nil, fmt.Errorf("%w: model call does not consume its preparation", ErrInvalidProtocol)
		}
	}
	if err := r.advance(call.Sequence, call.Context, accepted); err != nil {
		return nil, err
	}
	sent := r.offering.request(r.messages)
	if accepted != nil && accepted.Request != nil {
		sent.Messages, sent.Options = accepted.Request.Messages, accepted.Request.Options
	}
	return sent, nil
}

// respond adds a settled response and returns the round it proposes, if any.
func (r *recordedProcess) respond(effect run.EffectID, response *chat.Response) *RoundResults {
	if response.Message == nil {
		return nil
	}
	r.messages = append(r.messages, *response.Message)
	proposed := response.Message.ToolCalls()
	if len(proposed) == 0 || response.FinishReason != chat.FinishReasonToolCalls {
		return nil
	}
	r.round = &RoundResults{model: effect, sequence: r.sequence, proposal: response.Message, calls: make([]roundCall, len(proposed))}
	for index, call := range proposed {
		r.round.calls[index].ToolCall = call
	}
	return r.round
}
