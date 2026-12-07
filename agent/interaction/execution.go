package interaction

import (
	"context"
	"errors"
	"fmt"
	"math"
	"slices"

	"github.com/Tangerg/scope/agent/internal/strategy/child"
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

func (e *execution) acceptSteer(signals []run.Message) (uint32, error) {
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

func (e *execution) requestModel(turn run.Turn, consumedMessages uint32, appliedSteerSignalIDs []run.SignalID) (run.Transition, error) {
	if !e.definition.maxModelCalls.Allows(e.state.ModelCallCount, 1) {
		return stepfail.Transition(
			consumedMessages,
			FailureModelCallLimit.Kind(),
			FailureModelCallLimit.Code(),
			"Interaction reached its configured model-call limit before a final response",
		)
	}
	if e.state.ModelCallCount == math.MaxUint64 {
		return run.Transition{}, run.ErrCounterExhausted
	}
	input := e.state.WorkingContext
	call, err := e.nextModelCall(input, appliedSteerSignalIDs)
	if err != nil {
		return run.Transition{}, err
	}
	if e.definition.contextPolicy != nil {
		messages, err := e.definition.contextPolicy(call.request())
		if err != nil {
			return stepfail.Transition(consumedMessages, FailureContextPolicyFailed.Kind(), FailureContextPolicyFailed.Code(), err.Error())
		}
		if validationErr := chat.ValidateContextReplacement(e.state.WorkingContext.Messages, messages, call.Discovery != nil); validationErr != nil {
			return stepfail.Transition(consumedMessages, FailureContextPolicyFailed.Kind(), FailureContextPolicyFailed.Code(), validationErr.Error())
		}
		input.Messages = cloneMessages(messages)
		if policyErr := input.Validate(); policyErr != nil {
			return run.Transition{}, fmt.Errorf("%w: replacement model context: %w", ErrInvalidExecutionState, policyErr)
		}
		call, err = e.nextModelCall(input, appliedSteerSignalIDs)
		if err != nil {
			return run.Transition{}, err
		}
	}
	if trigger := e.definition.preparationTrigger; trigger != nil && trigger(call.ModelCallSequence, call.request()) {
		return e.emitPreparation(turn, consumedMessages, call)
	}
	return e.emitModelCall(turn, consumedMessages, call)
}

// nextModelCall describes the next model request. Effects encode it before the
// state changes again, so it borrows values.
func (e *execution) nextModelCall(input Input, appliedSteerSignalIDs []run.SignalID) (*modelCall, error) {
	visible, err := e.definition.tools.visibleTools(input.Messages)
	if err != nil {
		return nil, err
	}
	return &modelCall{
		ModelCallSequence:     e.state.ModelCallCount + 1,
		Request:               input,
		Tools:                 e.definition.modelDefinitions(visible),
		Discovery:             e.definition.tools.discovery,
		AppliedSteerSignalIDs: appliedSteerSignalIDs,
	}, nil
}

func (e *execution) emitModelCall(turn run.Turn, consumedMessages uint32, call *modelCall) (run.Transition, error) {
	effect, err := effectEnvelope{ModelCall: call}.effect(unrepeatable)
	if err != nil {
		return run.Transition{}, err
	}
	e.state.WorkingContext = call.Request
	e.state.PendingEffect = turn.EffectID(0)
	e.state.ModelCallCount = call.ModelCallSequence
	return run.Yield(consumedMessages, []run.Effect{effect})
}

// emitPreparation asks the ContextPreparer to prepare the next model call's
// context before that call is counted.
func (e *execution) emitPreparation(turn run.Turn, consumedMessages uint32, call *modelCall) (run.Transition, error) {
	effect, err := effectEnvelope{Preparation: call}.effect(unrepeatable)
	if err != nil {
		return run.Transition{}, err
	}
	e.state.PendingEffect = turn.EffectID(0)
	e.state.Preparation = &contextPreparation{Applied: slices.Clone(call.AppliedSteerSignalIDs)}
	return run.Yield(consumedMessages, []run.Effect{effect})
}

func (e *execution) acceptContext(turn run.Turn) (run.Transition, error) {
	arrival, err := e.collectEffectResult(turn.Messages, operationPrepare)
	if err != nil {
		return run.Transition{}, err
	}
	if !arrival.settled {
		return e.awaitPendingEffect(arrival)
	}
	e.state.PendingEffect = run.EffectID{}
	if arrival.failure.Valid() {
		return run.Fail(arrival.consumed, arrival.failure)
	}
	applied := e.state.Preparation.Applied
	e.state.Preparation = nil
	e.state.addSteer(arrival.steer)
	if e.state.PendingSteer != nil {
		// The completed preparation belongs to the earlier input. Re-plan from
		// the retained conversation so policy and retrieval apply once to the revised input.
		return e.requestModel(turn, arrival.consumed, append(applied, e.state.applyPendingSteer()...))
	}
	input := e.state.WorkingContext
	input.Messages = arrival.result.Prepared.Messages
	call, err := e.nextModelCall(input, applied)
	if err != nil {
		return run.Transition{}, err
	}
	return e.emitModelCall(turn, arrival.consumed, call)
}

// awaitPendingEffect keeps steering that arrived before the awaited settlement.
func (e *execution) awaitPendingEffect(arrival effectArrival) (run.Transition, error) {
	e.state.addSteer(arrival.steer)
	return run.Yield(arrival.consumed, nil)
}

func (e *execution) acceptModel(ctx context.Context, turn run.Turn) (run.Transition, error) {
	arrival, err := e.collectEffectResult(turn.Messages, operationModelCall)
	if err != nil {
		return run.Transition{}, err
	}
	if !arrival.settled {
		return e.awaitPendingEffect(arrival)
	}
	consumedMessages := arrival.consumed
	e.state.PendingEffect = run.EffectID{}
	if arrival.failure.Valid() {
		return run.Fail(consumedMessages, arrival.failure)
	}
	response := arrival.result.ModelResult.Response
	calls := proposedCalls(response)
	if len(calls) > 0 && !opensToolRound(response.Output.FinishReason) {
		return stepfail.Transition(
			consumedMessages,
			FailureToolCallsNotCompleted.Kind(),
			FailureToolCallsNotCompleted.Code(),
			fmt.Sprintf("model output ended with %q; tool calls were not executed", response.Output.FinishReason),
		)
	}
	e.state.addSteer(arrival.steer)
	visible, err := e.definition.tools.visibleTools(e.state.WorkingContext.Messages)
	if err != nil {
		return run.Transition{}, err
	}
	if len(calls) == 0 {
		if _, err := e.definition.admitOrderedProposal(ctx, response.Output.Message, visible); err != nil {
			return run.Transition{}, err
		}
		return e.acceptFinalModelResponse(turn, consumedMessages, response)
	}
	round := &toolCallRound{Response: response, calls: calls}
	if !executesToolCalls(round.Response.Output.FinishReason) {
		for range calls {
			round.reject("tool call was not executed because model output reached its token limit; emit the complete call again")
		}
	} else {
		rejection, err := e.definition.admitOrderedProposal(ctx, response.Output.Message, visible)
		if err != nil {
			return run.Transition{}, err
		}
		if rejection != "" {
			for range calls {
				round.reject(rejection)
			}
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
	message := finishedMessage(response)
	if message == nil {
		return run.Transition{}, fmt.Errorf("%w: model response has no finished assistant message", ErrInvalidModelResponse)
	}
	if e.state.PendingSteer == nil {
		return e.finishOrRetry(turn, consumedMessages, Output{
			ModelResponse: response,
			ModelCalls:    e.state.ModelCallCount,
		}, []chat.Message{*message})
	}
	e.state.appendToContext(*message)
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
	decision := AcceptCompletion()
	if e.definition.completionValidator != nil {
		candidate := CompletionCandidate{
			workingContext: e.state.WorkingContext.request(),
			output:         output.clone(),
			artifacts:      e.state.ArtifactRecords,
		}
		var err error
		decision, err = e.definition.completionValidator(candidate)
		if err != nil {
			return stepfail.Transition(
				consumedMessages,
				FailureCompletionValidatorFailed.Kind(),
				FailureCompletionValidatorFailed.Code(),
				err.Error(),
			)
		}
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
	e.state.appendToContext(slices.Concat(completionContext, []chat.Message{feedback})...)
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
		call := round.calls[index]
		results[index] = result.toolResult(call)
		direct = direct && result.Disposition == ResultSucceeded && e.definition.tools.completesDirectly(call.Name)
	}
	completionContext := []chat.Message{*round.Response.Output.Message, chat.NewToolMessage(results...)}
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
	e.state.appendToContext(completionContext...)
	return e.requestModel(turn, consumedMessages, e.state.applyPendingSteer())
}

func collectSteerSignals(messages []run.Message) (steerBatch, uint32, error) {
	var batch steerBatch
	for _, message := range messages {
		recognized, err := batch.collectSignal(message)
		if err != nil {
			return steerBatch{}, 0, err
		}
		if !recognized {
			return steerBatch{}, 0, ErrInvalidSteer
		}
	}
	return batch, uint32(len(messages)), nil
}

// effectArrival is what one Step received while awaiting a pending Effect.
// Steering may arrive without the settlement; failure is valid only when the
// settlement definitely failed.
type effectArrival struct {
	settled  bool
	result   resultEnvelope
	failure  run.Failure
	steer    steerBatch
	consumed uint32
}

func (e *execution) collectEffectResult(messages []run.Message, expected operation) (effectArrival, error) {
	arrival := effectArrival{consumed: uint32(len(messages))}
	for _, message := range messages {
		switch value := message.(type) {
		case run.Signal:
			if err := arrival.steer.collectInput(value); err != nil {
				return effectArrival{}, err
			}
		case run.Completion:
			if arrival.settled || value.Effect != e.state.PendingEffect {
				return effectArrival{}, ErrInvalidProtocol
			}
			envelope, failure, err := e.definition.decodeSettlement(expected, value.Outcome)
			if err != nil {
				return effectArrival{}, err
			}
			arrival.settled, arrival.result, arrival.failure = true, envelope, failure
		default:
			return effectArrival{}, ErrInvalidProtocol
		}
	}
	return arrival, nil
}

func (e *execution) scheduleCalls(ctx context.Context, turn run.Turn, consumed uint32, effects []run.Effect) (run.Transition, error) {
	batch := e.state.ToolRound.Batch
	calls := batch.window
	active := batch.active()
	limit := e.definition.concurrencyLimit(e.definition.callKind(calls[0]), len(calls))
	for index := len(batch.Invocations); index < len(calls) && active < limit; index++ {
		if err := ctx.Err(); err != nil {
			return run.Transition{}, err
		}
		id := turn.NextEffectID(effects)
		invocation, effect, err := e.declareCall(id, calls[index])
		if err != nil {
			return run.Transition{}, err
		}
		batch.Invocations = append(batch.Invocations, invocation)
		effects = append(effects, effect)
		active++
	}
	if active == 0 {
		e.state.ToolRound.finishCalls()
		return run.Continue(consumed)
	}
	waits, err := batch.waits()
	if err != nil {
		return run.Transition{}, err
	}
	return run.Yield(consumed, effects, waits...)
}

func (e *execution) declareCall(id run.EffectID, call chat.ToolCall) (callInvocation, run.Effect, error) {
	if delegate, ok := e.definition.delegate(call.Name); ok {
		spec, err := delegate.childSpec(e.state.ModelCallCount, call)
		if err != nil {
			return callInvocation{}, run.Effect{}, fmt.Errorf("%w: admitted delegation: %w", ErrInvalidExecutionState, err)
		}
		invocation, effect, err := child.Start(id, spec)
		if err != nil {
			return callInvocation{}, run.Effect{}, err
		}
		return callInvocation{Reference: id, Child: &invocation}, effect, nil
	}
	effect, err := (toolDispatchRequest{Call: call}).effect(e.definition.tools)
	if err != nil {
		return callInvocation{}, run.Effect{}, err
	}
	return callInvocation{Reference: id, Pending: &id}, effect, nil
}

func (e *execution) advanceCalls(ctx context.Context, turn run.Turn) (run.Transition, error) {
	batch := e.state.ToolRound.Batch
	var effects []run.Effect
	var steer steerBatch
	for offset, message := range turn.Messages {
		if recognized, steerErr := steer.collectSignal(message); steerErr != nil {
			return run.Transition{}, steerErr
		} else if recognized {
			continue
		}
		accepted := false
		for index := range batch.Invocations {
			invocation := &batch.Invocations[index]
			if invocation.Result != nil {
				continue
			}
			matched, failure, acceptErr := e.acceptCall(turn, message, batch.window[index], invocation, &effects)
			if acceptErr != nil {
				return run.Transition{}, acceptErr
			}
			if failure != nil {
				return run.Fail(uint32(offset+1), *failure)
			}
			if matched {
				accepted = true
				break
			}
		}
		if !accepted {
			return run.Transition{}, ErrInvalidProtocol
		}
	}
	e.state.addSteer(steer)
	return e.scheduleCalls(ctx, turn, uint32(len(turn.Messages)), effects)
}

func (e *execution) acceptCall(turn run.Turn, message run.Message, call chat.ToolCall, invocation *callInvocation, effects *[]run.Effect) (bool, *run.Failure, error) {
	if invocation.Child != nil {
		matched, err := invocation.acceptDelegate(message)
		return matched, nil, err
	}
	switch value := message.(type) {
	case run.Signal:
		effect, matched, err := invocation.acceptAnswer(call, value, turn.NextEffectID(*effects), e.definition.tools)
		if matched && err == nil {
			*effects = append(*effects, effect)
		}
		return matched, nil, err
	case run.Completion:
		return invocation.acceptToolSettlement(call, value, e.definition)
	default:
		return false, nil, nil
	}
}
