package interaction

import (
	"cmp"
	"fmt"
	"slices"

	"github.com/samber/lo"

	"github.com/Tangerg/scope/agent/internal/strategy/child"
	"github.com/Tangerg/scope/agent/run"
	"github.com/Tangerg/scope/core/chat"
	"github.com/Tangerg/scope/core/metering"
)

// HistoryProjection is a concurrent, read-only view of what the Interactions
// of one history committed: the conversation of each, every model and tool
// call with its outcome, the delegated children and the reported usage. It
// retains no execution or acknowledgment authority.
type HistoryProjection struct {
	conversations map[run.ProcessID]*conversation
	models        []*recordedModelCall
	tools         []*ToolCall
	rounds        []*RoundResults
	delegates     []DelegateAttribution
	calls         map[run.EffectID]projectedCall
	reported      []UsageEntry
}

// ProjectHistory reads the complete history of one tree and projects the
// processes that run the given Interaction Programs. A dispatch records only
// what the log does not hold yet, so this needs the history from its Start.
// It reads committed facts and never judges them: [run.Runtime.VerifyRecovery]
// proves that a Program wrote a log.
func ProjectHistory(log run.Log, interactions ...run.ProgramRef) (*HistoryProjection, error) {
	if !log.Complete() {
		return nil, fmt.Errorf("%w: a projection requires the complete history", ErrInvalidProtocol)
	}
	fold := historyFold{
		interactions: interactions,
		view: &HistoryProjection{
			conversations: make(map[run.ProcessID]*conversation), calls: make(map[run.EffectID]projectedCall),
		},
		processes: make(map[run.ProcessID]*recordedProcess),
		starts:    make(map[run.EffectID]run.Payload),
		delegates: make(map[run.ProcessID]projectedCall),
	}
	if _, err := log.Walk(fold.apply); err != nil {
		return nil, err
	}
	return fold.view, nil
}

// Conversation returns the messages process added to its Input, in the order
// its history commits them: responses, tool results, corrections and steering.
// It is what happened rather than what a model call was sent, so context
// policies and preparations leave it alone. The Step that consumes a steer adds
// its messages, even when no model call follows; a steer the process never
// consumed is not part of the conversation. A call without a result is
// answered by an error that says whether it started, so the messages complete
// every exchange at any point of the history, however the process ended.
func (h *HistoryProjection) Conversation(process run.ProcessID) []chat.Message {
	return h.conversations[process].messages()
}

// ModelCalls returns every model call in the order the history commits them.
// The calls of one projection share their values; clone one before changing it.
func (h *HistoryProjection) ModelCalls() []ModelCall {
	return lo.Map(h.models, func(call *recordedModelCall, _ int) ModelCall { return call.ModelCall })
}

// ToolCalls returns every Tool Effect in the order the history commits them.
// The calls of one projection share their values; clone one before changing it.
func (h *HistoryProjection) ToolCalls() []ToolCall { return lo.FromSlicePtr(h.tools) }

// UsageEntries returns the usage the history proves, ordered by Effect and
// receipt identity: each auxiliary receipt once, however many attempts
// reported it, and one generation for every settled model call that may have
// run. A generation keeps the counts an unknown outcome observed when its
// resolution reports none. Evidence that contradicts itself is an error.
func (h *HistoryProjection) UsageEntries() ([]UsageEntry, error) {
	reported := slices.Clone(h.reported)
	for _, call := range h.models {
		receipt, ran, err := call.generation()
		if err != nil {
			return nil, fmt.Errorf("resolution of %s: %w", call.EffectID, err)
		}
		if ran {
			reported = append(reported, UsageEntry{EffectID: call.EffectID, Receipt: receipt})
		}
	}
	var entries []UsageEntry
	receipts := make(receiptSet, len(reported))
	for _, entry := range reported {
		added, err := receipts.add(entry.Receipt)
		if err != nil {
			return nil, fmt.Errorf("usage of %s: %w", entry.EffectID, err)
		}
		if added {
			entries = append(entries, entry)
		}
	}
	slices.SortFunc(entries, func(a, b UsageEntry) int {
		return cmp.Or(a.EffectID.Compare(b.EffectID), cmp.Compare(a.Receipt.ID, b.Receipt.ID))
	})
	return entries, nil
}

// SettledResults returns the rounds with at least one settled call, in the
// order the history commits their proposals.
func (h *HistoryProjection) SettledResults() []RoundResults {
	var results []RoundResults
	for _, round := range h.rounds {
		if round.settled() {
			results = append(results, *round)
		}
	}
	return results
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
	return call.attribution(), true
}

type projectedCall struct {
	*roundCall
	model    run.EffectID
	dispatch *ToolCall
}

func (p projectedCall) settleDelegate(delegated child.Invocation) error {
	result, err := delegateResult(delegated)
	if err == nil {
		p.result = &result
	}
	return err
}

func (p projectedCall) attribution() ToolAttribution {
	return ToolAttribution{reference: p.reference, modelEffect: p.model, proposed: p.ToolCallIntent}
}

type historyFold struct {
	interactions []run.ProgramRef
	view         *HistoryProjection
	processes    map[run.ProcessID]*recordedProcess
	starts       map[run.EffectID]run.Payload
	delegates    map[run.ProcessID]projectedCall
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
			h.view.delegates = append(h.view.delegates, DelegateAttribution{ToolAttribution: call.attribution(), processID: record.Process})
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
	added := new(conversation)
	h.view.conversations[id] = added
	h.processes[id] = &recordedProcess{conversation: added, messages: decoded.Messages}
	return nil
}

func (h *historyFold) stepped(record run.Stepped, consumed run.Inbox) error {
	for intent := range record.Intents() {
		if spec, start := intent.Effect.ChildStart(); start {
			h.starts[intent.ID] = spec.Input
		}
	}
	process := h.processes[record.Process]
	if process == nil {
		return nil
	}
	steers, _, err := readSteers(consumed)
	if err != nil {
		return err
	}
	for intent := range record.Intents() {
		if err := h.declared(process, intent, steers); err != nil {
			return fmt.Errorf("effect %s: %w", intent.ID, err)
		}
	}
	process.conversation.add(steers...)
	return nil
}

func (h *historyFold) declared(process *recordedProcess, intent run.EffectIntent, steers []chat.Message) error {
	if spec, start := intent.Effect.ChildStart(); start {
		return h.claim(process.round, intent.ID, nil, func(proposed ToolCallIntent) bool {
			key, err := DelegateChildKey(proposed.ModelCallSequence, proposed.Call)
			return err == nil && key == spec.Key
		})
	}
	envelope, err := decodeEffect(intent.Effect.Payload())
	if err != nil {
		return err
	}
	switch {
	case envelope.Preparation != nil:
		return process.prepare(intent.ID, *envelope.Preparation, steers)
	case envelope.ModelCall != nil:
		call, callErr := process.call(intent.ID, *envelope.ModelCall, steers)
		if callErr != nil {
			return callErr
		}
		h.view.models = append(h.view.models, call)
		return nil
	default:
		return h.dispatchedTool(process, intent.ID, envelope.ToolCall.ToolCallIntent)
	}
}

func (h *historyFold) dispatchedTool(process *recordedProcess, effect run.EffectID, intent ToolCallIntent) error {
	call := &ToolCall{EffectID: effect, ToolCallIntent: intent}
	h.view.tools = append(h.view.tools, call)
	if !intent.ContinuationOf.Valid() {
		return h.claim(process.round, effect, call, func(proposed ToolCallIntent) bool { return proposed == intent })
	}
	resumed := h.view.calls[intent.ContinuationOf]
	if resumed.dispatch == nil || !intent.ContinuationOf.Precedes(effect) {
		return fmt.Errorf("%w: a continuation of no recorded call", ErrInvalidProtocol)
	}
	resumed.dispatch = call
	h.view.calls[effect] = resumed
	return nil
}

func (h *historyFold) claim(round *RoundResults, effect run.EffectID, dispatch *ToolCall, executes func(ToolCallIntent) bool) error {
	if round == nil {
		return fmt.Errorf("%w: a call without a proposal", ErrInvalidProtocol)
	}
	index := slices.IndexFunc(round.calls, func(call roundCall) bool { return executes(call.ToolCallIntent) })
	if index < 0 {
		return fmt.Errorf("%w: a call its model response did not propose", ErrInvalidProtocol)
	}
	call := &round.calls[index]
	call.reference = effect
	h.view.calls[effect] = projectedCall{roundCall: call, model: round.model, dispatch: dispatch}
	return nil
}

func (h *historyFold) settled(settled run.EffectSettled) error {
	call, called := h.view.calls[settled.ID]
	if _, start := h.starts[settled.ID]; start {
		delete(h.starts, settled.ID)
		if failure, failed := settled.Outcome.Failure(); called && failed {
			return call.settleDelegate(child.Rejected(failure))
		}
		return nil
	}
	process := h.processes[settled.ID.Process]
	if process == nil {
		return nil
	}
	op := operationPrepare
	switch {
	case called:
		op = operationToolCall
	case process.calling != nil && process.calling.EffectID == settled.ID:
		op = operationModelCall
	}
	recorded, err := op.read(settled.Outcome)
	if err != nil {
		return fmt.Errorf("settlement of %s: %w", settled.ID, err)
	}
	for _, receipt := range recorded.Receipts {
		h.view.reported = append(h.view.reported, UsageEntry{EffectID: settled.ID, Receipt: receipt})
	}
	switch op {
	case operationPrepare:
		if record := recorded.result.Prepared; record != nil {
			return process.accept(*record)
		}
	case operationModelCall:
		process.calling.settle(recorded.modelSettlement())
		if round := process.respond(recorded.result.ModelResult); round != nil {
			h.view.rounds = append(h.view.rounds, round)
		}
	case operationToolCall:
		call.dispatch.Settlement = new(recorded.toolSettlement(call.Call))
		if completion := recorded.completion(); completion != nil {
			call.result = completion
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
	return call.settleDelegate(child.Exited(exited.Termination))
}

type recordedModelCall struct {
	ModelCall
	observed observedWork
}

func (r *recordedModelCall) settle(outcome ModelSettlement) {
	if r.Settlement != nil {
		r.observed = r.Settlement.observed()
	}
	r.Settlement = &outcome
}

func (r *recordedModelCall) generation() (metering.Receipt, bool, error) {
	switch {
	case r.Settlement == nil:
		return metering.Receipt{}, false, nil
	case r.Settlement.Outcome == ModelOutcomeNotExecuted:
		return metering.Receipt{}, false, operationModelCall.admit(FailureModelNotExecuted, r.observed)
	}
	receipt := metering.GenerationReceipt(r.EffectID.String(), r.Settlement.Response)
	observed := metering.GenerationReceipt(r.EffectID.String(), r.observed.Response)
	receipt.Model = cmp.Or(receipt.Model, observed.Model)
	if receipt.Counts == (metering.Counts{}) {
		receipt.Counts = observed.Counts
	}
	return receipt, true, nil
}

type recordedProcess struct {
	conversation *conversation
	messages     []chat.Message
	offering     *offering
	sequence     uint64
	calling      *recordedModelCall
	round        *RoundResults
	preparing    run.EffectID
	prepared     *PreparedContext
}

func (r *recordedProcess) advance(sequence uint64, change contextChange, steers []chat.Message, accepted *PreparedContext) error {
	base, correction := r.messages, change.Correction
	if round := r.round; round != nil {
		if correction != "" && !round.started() {
			round.reject(correction)
			correction = ""
		}
		if !round.Complete() {
			return fmt.Errorf("%w: a dispatch before its tool round settled", ErrInvalidProtocol)
		}
		base = append(base, round.toolMessage())
	}
	if correction != "" {
		message := correctionMessage(correction)
		r.conversation.add(message)
		base = append(base, message)
	}
	base = append(base, steers...)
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
	*r = recordedProcess{conversation: r.conversation, messages: messages, offering: r.offering, sequence: sequence}
	return nil
}

func (r *recordedProcess) prepare(effect run.EffectID, dispatch preparationDispatch, steers []chat.Message) error {
	err := r.advance(dispatch.Sequence, dispatch.Context, steers, nil)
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

func (r *recordedProcess) call(effect run.EffectID, dispatch modelDispatch, steers []chat.Message) (*recordedModelCall, error) {
	var accepted *PreparedContext
	if dispatch.PreparedBy.Valid() {
		accepted = r.prepared
		if accepted == nil || dispatch.PreparedBy != r.preparing.Position() || dispatch.Sequence != r.sequence || len(steers) != 0 {
			return nil, fmt.Errorf("%w: model call does not consume its preparation", ErrInvalidProtocol)
		}
	}
	if err := r.advance(dispatch.Sequence, dispatch.Context, steers, accepted); err != nil {
		return nil, err
	}
	sent := r.offering.request(r.messages)
	if accepted != nil && accepted.Request != nil {
		sent.Messages, sent.Options = accepted.Request.Messages, accepted.Request.Options
	}
	r.calling = &recordedModelCall{ModelCall: ModelCall{EffectID: effect, ModelCallIntent: dispatch.ModelCallIntent, Request: sent}}
	return r.calling, nil
}

func (r *recordedProcess) respond(response *chat.Response) *RoundResults {
	if response == nil || response.Message == nil {
		return nil
	}
	r.messages = append(r.messages, *response.Message)
	r.conversation.add(*response.Message)
	proposed := toolCallIntents(r.sequence, response.Message)
	if len(proposed) == 0 {
		return nil
	}
	r.round = &RoundResults{model: r.calling.EffectID, sequence: r.sequence, calls: make([]roundCall, len(proposed))}
	for index, intent := range proposed {
		r.round.calls[index].ToolCallIntent = intent
	}
	r.conversation.addRound(r.round)
	return r.round
}
