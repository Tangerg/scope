package interaction

import (
	"context"
	"errors"
	"fmt"
	"slices"

	"github.com/Tangerg/scope/agent/internal/strategy/stepfail"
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
	case phaseToolRound:
		return e.continueToolRound(ctx, turn)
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
	consumed, err := e.acceptSteer(turn.Messages)
	if err != nil {
		return run.Transition{}, err
	}
	return e.requestModel(turn, consumed, e.state.applyPendingSteer())
}

func (e *execution) continueToolRound(ctx context.Context, turn run.Turn) (run.Transition, error) {
	consumed, err := e.acceptSteer(turn.Messages)
	if err != nil {
		return run.Transition{}, err
	}
	if e.state.ToolRound.answered() {
		return e.finishToolRound(turn, consumed)
	}
	return e.advanceToolCallBatch(ctx, turn, consumed)
}

func (e *execution) acceptSteer(signals run.Inbox) (uint32, error) {
	steer, consumed, err := collectSteerSignals(signals)
	if err != nil {
		return 0, err
	}
	e.state.addSteer(steer)
	return consumed, nil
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
		return stepfail.Transition(
			consumedMessages,
			FailureModelCallLimit.Kind(),
			FailureModelCallLimit.Code(),
			"Interaction reached its configured model-call limit before a final response",
		)
	}
	original, err := e.state.nextModelRequest()
	if err != nil {
		return run.Transition{}, err
	}
	request, err := original.applyPolicy(e.definition)
	if err != nil {
		return stepfail.Transition(consumedMessages, FailureContextPolicyFailed.Kind(), FailureContextPolicyFailed.Code(), err.Error())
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
		ModelCallIntent: intent, Context: e.definition.recordContext(e.state.recorded, request.context),
	}}.effect(unrepeatable)
	if err != nil {
		return run.Transition{}, err
	}
	e.state.WorkingContext, e.state.recorded = request.context, request.context
	e.state.pending, e.state.sent = turn.EffectID(0), sent
	e.state.ModelCallCount = request.sequence
	return run.Yield(consumedMessages, []run.Effect{effect})
}

// emitPreparation asks the ContextPreparer to prepare the next model call's
// context before that call is counted.
func (e *execution) emitPreparation(turn run.Turn, consumedMessages uint32, request modelRequest, applied []run.SignalID) (run.Transition, error) {
	effect, err := effectEnvelope{Preparation: &preparationDispatch{
		Sequence: request.sequence, Context: e.definition.recordContext(e.state.recorded, request.context),
	}}.effect(unrepeatable)
	if err != nil {
		return run.Transition{}, err
	}
	e.state.recorded = request.context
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
	if e.state.PendingSteer != nil {
		// The completed preparation belongs to the earlier input. Re-plan from
		// the retained conversation so policy and retrieval apply once to the revised input.
		return e.requestModel(turn, arrival.consumed, append(pending.Applied, e.state.applyPendingSteer()...))
	}
	request, once, err := pending.offer.accept(e.definition, *arrival.result.Prepared)
	if err != nil {
		return run.Transition{}, err
	}
	// The settlement already records the messages the preparation retained.
	e.state.recorded.Messages = request.context.Messages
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
	if len(calls) > 0 && !opensToolRound(response.FinishReason) {
		return stepfail.Transition(
			consumedMessages,
			FailureToolCallsNotCompleted.Kind(),
			FailureToolCallsNotCompleted.Code(),
			fmt.Sprintf("model output ended with %q; tool calls were not executed", response.FinishReason),
		)
	}
	var rejection string
	if len(calls) > 0 && !executesToolCalls(response.FinishReason) {
		rejection = "tool call was not executed because model output reached its token limit; emit the complete call again"
	} else {
		rejection, err = calls.admit(ctx, e.definition, e.state.ModelCallCount)
		if err != nil {
			return run.Transition{}, err
		}
	}
	if len(calls) == 0 {
		return e.acceptFinalModelResponse(turn, consumedMessages, response)
	}
	round := &toolCallRound{Response: response, calls: calls}
	if rejection != "" {
		round.Results = make([]toolCallResult, len(calls))
		for index := range round.Results {
			round.Results[index] = rejectedCallResult(rejection)
		}
	}
	e.state.ToolRound = round
	return run.Continue(consumedMessages)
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
	if e.state.PendingSteer == nil {
		return e.finishOrRetry(turn, consumedMessages, Output{
			ModelResponse: response,
			ModelCalls:    e.state.ModelCallCount,
		}, []chat.Message{*message})
	}
	e.state.WorkingContext.append(*message)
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
			return stepfail.Transition(
				consumedMessages,
				FailureResponseByteLimit.Kind(),
				FailureResponseByteLimit.Code(),
				"final response exceeds the deliverable payload size limit",
			)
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
		return stepfail.Transition(
			consumedMessages,
			FailureCompletionValidatorFailed.Kind(),
			FailureCompletionValidatorFailed.Code(),
			err.Error(),
		)
	}
	if !decision.Valid() {
		return stepfail.Transition(
			consumedMessages,
			FailureCompletionDecisionInvalid.Kind(),
			FailureCompletionDecisionInvalid.Code(),
			"CompletionValidator returned an invalid decision",
		)
	}
	if decision.Accepted() {
		return e.complete(consumedMessages, output)
	}
	feedback := chat.NewUserMessage(chat.NewTextPart(decision.Feedback()))
	e.state.WorkingContext.append(slices.Concat(completionContext, []chat.Message{feedback})...)
	return e.requestModel(turn, consumedMessages, nil)
}

func (e *execution) advanceToolCallBatch(ctx context.Context, turn run.Turn, consumedMessages uint32) (run.Transition, error) {
	round := e.state.ToolRound
	window, err := round.batchWindow(ctx, e.definition)
	if err != nil {
		return run.Transition{}, err
	}
	round.Batch = &callBatch{window: window}
	return e.scheduleCalls(ctx, turn, consumedMessages, nil)
}

func (e *execution) finishToolRound(turn run.Turn, consumedMessages uint32) (run.Transition, error) {
	round := e.state.ToolRound
	results := make([]chat.ToolResult, len(round.Results))
	direct := e.state.PendingSteer == nil
	for index, result := range round.Results {
		call := *round.calls[index].ToolCall
		results[index] = result.toolResult(call)
		direct = direct && result.Disposition == ResultSucceeded && e.definition.tools.completesDirectly(call.Name)
	}
	completionContext := []chat.Message{*round.Response.Message, chat.NewToolMessage(results...)}
	if err := e.state.recordRoundArtifacts(e.definition); err != nil {
		return run.Transition{}, err
	}
	e.state.ToolRound = nil
	if direct {
		return e.finishOrRetry(turn, consumedMessages, Output{
			DirectToolResults: results,
			ModelCalls:        e.state.ModelCallCount,
		}, completionContext)
	}
	e.state.WorkingContext.append(completionContext...)
	return e.requestModel(turn, consumedMessages, e.state.applyPendingSteer())
}

func collectSteerSignals(messages run.Inbox) (steerBatch, uint32, error) {
	var batch steerBatch
	for _, message := range messages.All {
		recognized, err := batch.collectSignal(message)
		if err != nil {
			return steerBatch{}, 0, err
		}
		if !recognized {
			return steerBatch{}, 0, ErrInvalidSteer
		}
	}
	return batch, uint32(messages.Len()), nil
}

// effectArrival is what one Step received while awaiting a pending Effect.
// Steering may arrive without the settlement; failure is valid only when the
// settlement definitely failed.
type effectArrival struct {
	position run.EffectPosition
	result   resultEnvelope
	failure  run.Failure
	consumed uint32
}

func (e *execution) collectEffectResult(messages run.Inbox, expected operation) (effectArrival, error) {
	arrival := effectArrival{consumed: uint32(messages.Len())}
	var steer steerBatch
	for _, message := range messages.All {
		switch value := message.(type) {
		case run.Signal:
			recognized, err := steer.collectSignal(value)
			if err != nil {
				return effectArrival{}, err
			}
			if !recognized {
				return effectArrival{}, ErrInvalidSteer
			}
		case run.Completion:
			if value.Effect != e.state.pending {
				return effectArrival{}, ErrInvalidProtocol
			}
			envelope, failure, err := e.definition.decodeSettlement(expected, value.Outcome)
			if err != nil {
				return effectArrival{}, err
			}
			arrival.position, arrival.result, arrival.failure = value.Effect.Position(), envelope, failure
			e.state.pending, e.state.sent = run.EffectID{}, nil
		default:
			return effectArrival{}, ErrInvalidProtocol
		}
	}
	e.state.addSteer(steer)
	return arrival, nil
}

func (e *execution) scheduleCalls(ctx context.Context, turn run.Turn, consumed uint32, effects []run.Effect) (run.Transition, error) {
	batch := e.state.ToolRound.Batch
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
		effect, declareErr := calls[len(batch.Invocations)].effect(e.definition.tools)
		if declareErr != nil {
			return run.Transition{}, declareErr
		}
		id := turn.NextEffectID(effects)
		batch.Invocations = append(batch.Invocations, callInvocation{reference: id.Position()})
		effects = append(effects, effect)
	}
	if active+available == 0 {
		e.state.ToolRound.finishCalls()
		return run.Continue(consumed)
	}
	return run.Yield(consumed, effects, waits...)
}

func (e *execution) advanceCalls(ctx context.Context, turn run.Turn) (run.Transition, error) {
	batch := e.state.ToolRound.Batch
	var effects []run.Effect
	var steer steerBatch
	for offset, message := range turn.Messages.All {
		switch value := message.(type) {
		case run.Completion:
			if value.Effect.Process != turn.Process {
				return run.Transition{}, ErrInvalidProtocol
			}
			failure, err := batch.complete(value, e.definition)
			if err != nil {
				return run.Transition{}, err
			}
			if failure != nil {
				return run.Fail(uint32(offset+1), *failure)
			}
		case run.Exit:
			if err := batch.exit(turn.Process, value); err != nil {
				return run.Transition{}, err
			}
		case run.Signal:
			if recognized, steerErr := steer.collectSignal(value); steerErr != nil {
				return run.Transition{}, steerErr
			} else if recognized {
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
	e.state.addSteer(steer)
	return e.scheduleCalls(ctx, turn, uint32(turn.Messages.Len()), effects)
}
