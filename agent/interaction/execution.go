package interaction

import (
	"context"
	"errors"
	"fmt"
	"slices"

	"github.com/Tangerg/scope/agent/run"
	"github.com/Tangerg/scope/core/chat"
)

type execution struct {
	definition *definition
	state      executionState
}

func (e *execution) Step(ctx context.Context, turn run.Turn) (run.Transition, error) {
	if err := ctx.Err(); err != nil {
		return run.Transition{}, err
	}
	switch e.state.phase() {
	case phaseReadyModel:
		return e.startModelCall(turn)
	case phaseAwaitingContext:
		return e.acceptContext(turn)
	case phaseAwaitingModel:
		return e.acceptModel(ctx, turn)
	case phaseAwaitingCalls:
		return e.advanceCalls(ctx, turn)
	default:
		return run.Transition{}, ErrInvalidExecutionState
	}
}

func (e *execution) startModelCall(turn run.Turn) (run.Transition, error) {
	for _, message := range turn.Messages.All {
		signal, ok := message.(run.Signal)
		if !ok {
			return run.Transition{}, ErrInvalidSteer
		}
		if err := e.state.PendingSteer.collect(signal); err != nil {
			return run.Transition{}, err
		}
	}
	return e.requestModel(turn, uint32(turn.Messages.Len()), e.state.applyPendingSteer())
}

func (e *execution) Snapshot() (run.ExecutionState, error) {
	return e.state.snapshot()
}

// Operand supplies the conversation a model call or its preparation works on.
// After Restore a model call in flight has none, because it may not repeat.
func (e *execution) Operand(effect run.EffectID) any {
	switch {
	case effect != e.state.pending:
		return nil
	case e.state.Preparation != nil:
		return e.state.Preparation.offer
	case e.state.sent != nil:
		return e.state.sent
	default:
		return nil
	}
}

func (e *execution) requestModel(turn run.Turn, consumedMessages uint32, appliedSteerSignalIDs []run.SignalID) (run.Transition, error) {
	if !e.definition.maxModelCalls.Allows(e.state.ModelCallCount, 1) {
		return run.Fail(consumedMessages, FailureModelCallLimit.Failure("Interaction reached its configured model-call limit before a final response"))
	}
	original, err := e.state.nextModelRequest()
	if err != nil {
		return run.Transition{}, err
	}
	request, err := original.applyPolicy(e.definition)
	if err != nil {
		return run.Fail(consumedMessages, FailureContextPolicyFailed.Failure(err.Error()))
	}
	sent := request.offer(e.definition, nil)
	if trigger := e.definition.preparationTrigger; trigger != nil && trigger(request.sequence, sent.Clone()) {
		return e.emitPreparation(turn, consumedMessages, request, appliedSteerSignalIDs)
	}
	return e.emitModel(turn, consumedMessages, request, sent, ModelCallIntent{AppliedSteerSignalIDs: appliedSteerSignalIDs})
}

func (e *execution) emitModel(turn run.Turn, consumedMessages uint32, request modelRequest, sent *chat.Request, intent ModelCallIntent) (run.Transition, error) {
	intent.Sequence = request.sequence
	effect, err := effectEnvelope{ModelCall: &modelDispatch{
		ModelCallIntent: intent, Context: e.state.recorded.declare(e.definition, request.context),
	}}.effect(unrepeatable)
	if err != nil {
		return run.Transition{}, err
	}
	e.state.WorkingContext = request.context
	e.state.pending, e.state.sent = turn.EffectID(0), sent
	e.state.ModelCallCount = request.sequence
	return run.Yield(consumedMessages, []run.Effect{effect})
}

// emitPreparation asks the ContextPreparer to prepare the next model call's
// context before that call is counted.
func (e *execution) emitPreparation(turn run.Turn, consumedMessages uint32, request modelRequest, applied []run.SignalID) (run.Transition, error) {
	effect, err := effectEnvelope{Preparation: &preparationDispatch{
		Sequence: request.sequence, Context: e.state.recorded.declare(e.definition, request.context),
	}}.effect(unrepeatable)
	if err != nil {
		return run.Transition{}, err
	}
	e.state.pending = turn.EffectID(0)
	e.state.Preparation = &contextPreparation{Applied: applied, offer: request}
	return run.Yield(consumedMessages, []run.Effect{effect})
}

func (e *execution) acceptContext(turn run.Turn) (run.Transition, error) {
	arrival, err := e.collectEffectResult(turn.Messages, operationPrepare)
	if err != nil {
		return run.Transition{}, err
	}
	if !arrival.position.Valid() {
		return run.Yield(arrival.consumed, nil)
	}
	if arrival.failure.Valid() {
		return run.Fail(arrival.consumed, arrival.failure)
	}
	pending := e.state.Preparation
	e.state.Preparation = nil
	if !e.state.PendingSteer.empty() {
		// The completed preparation belongs to the earlier input. Re-plan from
		// the retained conversation so policy and retrieval apply once to the revised input.
		return e.requestModel(turn, arrival.consumed, append(pending.Applied, e.state.applyPendingSteer()...))
	}
	request, once, err := pending.offer.accept(e.definition, *arrival.result.Prepared)
	if err != nil {
		return run.Transition{}, err
	}
	// The settlement already records the messages the preparation retained.
	e.state.recorded.messages = request.context.Messages
	return e.emitModel(turn, arrival.consumed, request, request.offer(e.definition, once), ModelCallIntent{
		PreparedBy: arrival.position, AppliedSteerSignalIDs: pending.Applied, Annotation: arrival.result.Prepared.Annotation,
	})
}

func (e *execution) acceptModel(ctx context.Context, turn run.Turn) (run.Transition, error) {
	arrival, err := e.collectEffectResult(turn.Messages, operationModelCall)
	if err != nil {
		return run.Transition{}, err
	}
	if !arrival.position.Valid() {
		return run.Yield(arrival.consumed, nil)
	}
	consumedMessages := arrival.consumed
	if arrival.failure.Valid() {
		return run.Fail(consumedMessages, arrival.failure)
	}
	response := arrival.result.ModelResult
	calls, err := e.definition.tools.propose(response.Message, e.state.WorkingContext.visible)
	if err != nil {
		return run.Transition{}, err
	}
	if len(calls) == 0 {
		return e.acceptFinalModelResponse(turn, consumedMessages, response)
	}
	var rejection string
	switch response.FinishReason {
	case chat.FinishReasonToolCalls:
		rejection, err = calls.admit(ctx, e.definition, e.state.ModelCallCount)
		if err != nil {
			return run.Transition{}, err
		}
	case chat.FinishReasonLength:
		rejection = "tool call was not executed because model output reached its token limit; emit the complete call again"
	default:
		return run.Fail(consumedMessages, FailureToolCallsNotCompleted.Failure(fmt.Sprintf("model output ended with %q; tool calls were not executed", response.FinishReason)))
	}
	if rejection != "" {
		e.state.appendRecorded(*response.Message)
		e.state.appendDeclared(calls.rejected(rejection))
		return e.requestModel(turn, consumedMessages, e.state.applyPendingSteer())
	}
	return e.advanceRound(ctx, turn, &toolCallRound{Response: response, calls: calls}, consumedMessages)
}

func (e *execution) acceptFinalModelResponse(
	turn run.Turn,
	consumedMessages uint32,
	response *chat.Response,
) (run.Transition, error) {
	message := response.Message
	if message == nil {
		return run.Transition{}, fmt.Errorf("%w: model response has no finished assistant message", ErrInvalidModelResponse)
	}
	if e.state.PendingSteer.empty() {
		return e.finishOrRetry(turn, consumedMessages, Output{
			ModelResponse: response,
			ModelCalls:    e.state.ModelCallCount,
		}, []chat.Message{*message})
	}
	e.state.appendRecorded(*message)
	return e.requestModel(turn, consumedMessages, e.state.applyPendingSteer())
}

// complete admits an Output by the canonical payload encoding the Runtime
// delivers, so a response too large to deliver becomes a definite failure here
// rather than an opaque encode error that strands the Interaction. finishOrRetry
// already validated the Output, so size is the only encode failure left.
func (e *execution) complete(consumedMessages uint32, output Output) (run.Transition, error) {
	encoded, err := run.EncodePayload(output)
	if err != nil {
		if errors.Is(err, run.ErrPayloadTooLarge) {
			return run.Fail(consumedMessages, FailureResponseByteLimit.Failure("final response exceeds the deliverable payload size limit"))
		}
		return run.Transition{}, err
	}
	return run.Complete(consumedMessages, encoded)
}

// finishOrRetry receives an Output both producers assemble from admitted
// evidence, so it already satisfies Output.Validate.
func (e *execution) finishOrRetry(
	turn run.Turn,
	consumedMessages uint32,
	output Output,
	completionContext []chat.Message,
) (run.Transition, error) {
	decision, err := e.definition.output.decide(output.ModelResponse)
	if validate := e.definition.completionValidator; err == nil && decision.Accepted() && validate != nil {
		decision, err = validate(CompletionCandidate{
			workingContext: e.definition.output.project(e.state.WorkingContext.Input).view(),
			output:         output,
			artifacts:      e.state.ArtifactRecords,
		})
	}
	if err != nil {
		return run.Fail(consumedMessages, FailureCompletionValidatorFailed.Failure(err.Error()))
	}
	if !decision.Valid() {
		return run.Fail(consumedMessages, FailureCompletionDecisionInvalid.Failure("CompletionValidator returned an invalid decision"))
	}
	if decision.Accepted() {
		return e.complete(consumedMessages, output)
	}
	e.state.appendRecorded(completionContext...)
	e.state.appendDeclared(chat.NewUserMessage(chat.NewTextPart(decision.Feedback())))
	return e.requestModel(turn, consumedMessages, nil)
}

// advanceRound opens the round's next window in the Step that settled the
// previous one, so only a round with calls in flight outlives a Step.
func (e *execution) advanceRound(ctx context.Context, turn run.Turn, round *toolCallRound, consumedMessages uint32) (run.Transition, error) {
	if len(round.Results) == len(round.calls) {
		e.state.ToolRound = nil
		return e.finishToolRound(turn, round, consumedMessages)
	}
	window, err := round.nextWindow(ctx, e.definition)
	if err != nil {
		return run.Transition{}, err
	}
	e.state.ToolRound = round
	if window[0].child != nil {
		effects, err := round.startDelegates(ctx, turn.Process, window)
		if err != nil {
			return run.Transition{}, err
		}
		return run.Yield(consumedMessages, effects)
	}
	round.Batch = callBatch{window: window}
	return e.scheduleCalls(ctx, turn, consumedMessages, nil)
}

func (e *execution) finishToolRound(turn run.Turn, round *toolCallRound, consumedMessages uint32) (run.Transition, error) {
	results := make([]chat.ToolResult, len(round.Results))
	direct := e.state.PendingSteer.empty()
	for index, result := range round.Results {
		call := *round.calls[index].ToolCall
		results[index] = result.toolResult(call)
		direct = direct && result.Disposition == ResultSucceeded && e.definition.tools.completesDirectly(call.Name)
	}
	completionContext := []chat.Message{*round.Response.Message, chat.NewToolMessage(results...)}
	if err := e.state.recordArtifacts(e.definition, round); err != nil {
		return run.Transition{}, err
	}
	if direct {
		return e.finishOrRetry(turn, consumedMessages, Output{
			DirectToolResults: results,
			ModelCalls:        e.state.ModelCallCount,
		}, completionContext)
	}
	e.state.appendRecorded(completionContext...)
	return e.requestModel(turn, consumedMessages, e.state.applyPendingSteer())
}

// effectArrival is what one Step received while awaiting a pending Effect.
// Steering may arrive without the settlement; position is valid only with it.
type effectArrival struct {
	attempt
	position run.EffectPosition
	consumed uint32
}

func (e *execution) collectEffectResult(messages run.Inbox, expected operation) (effectArrival, error) {
	arrival := effectArrival{consumed: uint32(messages.Len())}
	for _, message := range messages.All {
		switch value := message.(type) {
		case run.Signal:
			if err := e.state.PendingSteer.collect(value); err != nil {
				return effectArrival{}, err
			}
		case run.Completion:
			if value.Effect != e.state.pending {
				return effectArrival{}, ErrInvalidProtocol
			}
			settled, err := e.definition.readDelivered(expected, value.Outcome)
			if err != nil {
				return effectArrival{}, err
			}
			arrival.position, arrival.attempt = value.Effect.Position(), settled
			e.state.pending, e.state.sent = run.EffectID{}, nil
		default:
			return effectArrival{}, ErrInvalidProtocol
		}
	}
	return arrival, nil
}

func (e *execution) scheduleCalls(ctx context.Context, turn run.Turn, consumed uint32, effects []run.Effect) (run.Transition, error) {
	round := e.state.ToolRound
	batch := &round.Batch
	calls := batch.window
	active, waits, err := batch.obligations()
	if err != nil {
		return run.Transition{}, err
	}
	available := min(batch.limit(e.definition)-active, len(calls)-len(batch.Invocations))
	batch.Invocations = slices.Grow(batch.Invocations, available)
	effects = slices.Grow(effects, available)
	for range available {
		if err = ctx.Err(); err != nil {
			return run.Transition{}, err
		}
		call := toolDispatchRequest{Call: *calls[len(batch.Invocations)].ToolCall}
		effect, declareErr := call.effect(e.definition.tools)
		if declareErr != nil {
			return run.Transition{}, declareErr
		}
		id := turn.NextEffectID(effects)
		batch.Invocations = append(batch.Invocations, callInvocation{reference: id.Position()})
		effects = append(effects, effect)
	}
	if active+available == 0 {
		round.finishBatch()
		return e.advanceRound(ctx, turn, round, consumed)
	}
	return run.Yield(consumed, effects, waits...)
}

func (e *execution) advanceCalls(ctx context.Context, turn run.Turn) (run.Transition, error) {
	round := e.state.ToolRound
	batch := &round.Batch
	var effects []run.Effect
	for offset, message := range turn.Messages.All {
		switch value := message.(type) {
		case run.Completion:
			if value.Effect.Process != turn.Process {
				return run.Transition{}, ErrInvalidProtocol
			}
			failure, err := batch.settle(value, e.definition)
			if err != nil {
				return run.Transition{}, err
			}
			if failure.Valid() {
				return run.Fail(uint32(offset+1), failure)
			}
		case run.Exit, run.StartRejection:
			if round.Delegates.Accept(message) < 0 {
				return run.Transition{}, ErrInvalidProtocol
			}
		case run.Signal:
			if !value.Wait().Valid() {
				if err := e.state.PendingSteer.collect(value); err != nil {
					return run.Transition{}, err
				}
				continue
			}
			effect, err := batch.answer(value, turn.NextEffectID(effects), e.definition.tools)
			if err != nil {
				return run.Transition{}, err
			}
			effects = append(effects, effect)
		default:
			return run.Transition{}, ErrInvalidProtocol
		}
	}
	consumed := uint32(turn.Messages.Len())
	if round.Delegates.Len() > 0 {
		return e.followDelegates(ctx, turn, consumed)
	}
	return e.scheduleCalls(ctx, turn, consumed, effects)
}

func (e *execution) followDelegates(ctx context.Context, turn run.Turn, consumed uint32) (run.Transition, error) {
	round := e.state.ToolRound
	if round.Delegates.Open() > 0 {
		return run.Yield(consumed, nil)
	}
	if err := round.finishDelegates(); err != nil {
		return run.Transition{}, err
	}
	return e.advanceRound(ctx, turn, round, consumed)
}
