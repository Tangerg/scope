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
	if len(turn.Inbox.Messages()) != 0 {
		return run.Transition{}, fmt.Errorf("%w: no operation awaits an answer", ErrInvalidProtocol)
	}
	return e.requestModel(turn, nil)
}

func (e *execution) Snapshot() (run.ExecutionState, error) {
	return e.state.snapshot()
}

func (e *execution) Operand(effect run.EffectID) any {
	switch {
	case effect != e.state.pending:
		return nil
	case e.state.Preparation != nil:
		return e.state.Preparation.offer
	case e.state.sent.request != nil:
		return e.state.sent
	default:
		return nil
	}
}

func (e *execution) requestModel(turn run.Turn, superseded []run.SignalID) (run.Transition, error) {
	if !e.definition.maxModelCalls.Allows(e.state.ModelCallCount, 1) {
		return run.Fail(FailureModelCallLimitExceeded.Failure("Interaction reached its configured model-call limit before a final response"))
	}
	consumed, err := e.state.steer(turn.Inbox)
	if err != nil {
		return run.Transition{}, err
	}
	transition, err := e.declareModelCall(turn, slices.Concat(superseded, consumed))
	if err != nil {
		return run.Transition{}, err
	}
	return transition.ConsumeSignals(consumed...)
}

func (e *execution) declareModelCall(turn run.Turn, steers []run.SignalID) (run.Transition, error) {
	original, err := e.state.nextModelRequest()
	if err != nil {
		return run.Transition{}, err
	}
	request, err := original.applyPolicy(e.definition)
	if err != nil {
		return run.Fail(FailureContextPolicyFailed.Failure(err.Error()))
	}
	sent := request.offer(e.definition, nil)
	if e.definition.prepares(request.sequence, sent) {
		return e.emitPreparation(turn, request, steers)
	}
	return e.emitModel(turn, request, modelOperand{request: sent, steers: steers}, ModelCallIntent{})
}

func (e *execution) emitModel(turn run.Turn, request modelRequest, sent modelOperand, intent ModelCallIntent) (run.Transition, error) {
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
	return run.Yield([]run.Effect{effect})
}

func (e *execution) emitPreparation(turn run.Turn, request modelRequest, steers []run.SignalID) (run.Transition, error) {
	effect, err := effectEnvelope{Preparation: &preparationDispatch{
		Sequence: request.sequence, Context: e.state.recorded.declare(e.definition, request.context),
	}}.effect(unrepeatable)
	if err != nil {
		return run.Transition{}, err
	}
	e.state.pending = turn.EffectID(0)
	e.state.Preparation = &contextPreparation{Steers: steers, offer: request}
	return run.Yield([]run.Effect{effect})
}

func (e *execution) acceptContext(turn run.Turn) (run.Transition, error) {
	arrival, err := e.collectEffectResult(turn, operationPrepare)
	if err != nil {
		return run.Transition{}, err
	}
	if !arrival.position.Valid() {
		return run.Yield(nil)
	}
	if arrival.failure.Valid() {
		return run.Fail(arrival.failure)
	}
	pending := e.state.Preparation
	e.state.Preparation = nil
	if steered(turn) {
		return e.requestModel(turn, pending.Steers)
	}
	request, once, err := pending.offer.accept(e.definition, *arrival.result.Prepared)
	if err != nil {
		return run.Transition{}, err
	}
	e.state.recorded.messages = request.context.Messages
	return e.emitModel(turn, request, modelOperand{request: request.offer(e.definition, once), steers: pending.Steers}, ModelCallIntent{
		PreparedBy: arrival.position, Annotation: arrival.result.Prepared.Annotation,
	})
}

func (e *execution) acceptModel(ctx context.Context, turn run.Turn) (run.Transition, error) {
	arrival, err := e.collectEffectResult(turn, operationModelCall)
	if err != nil {
		return run.Transition{}, err
	}
	if !arrival.position.Valid() {
		return run.Yield(nil)
	}
	if arrival.failure.Valid() {
		return run.Fail(arrival.failure)
	}
	response := arrival.result.ModelResult
	calls, err := e.definition.tools.propose(response.Message, e.state.WorkingContext.visible)
	if err != nil {
		return run.Transition{}, err
	}
	if len(calls) == 0 {
		return e.acceptFinalModelResponse(turn, response)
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
		return run.Fail(FailureToolCallsNotCompleted.Failure(fmt.Sprintf("model output ended with %q; tool calls were not executed", response.FinishReason)))
	}
	if rejection != "" {
		e.state.appendRecorded(*response.Message)
		e.state.appendDeclared(calls.rejected(rejection))
		return e.requestModel(turn, nil)
	}
	return e.advanceRound(ctx, turn, &toolCallRound{Response: response, calls: calls})
}

func (e *execution) acceptFinalModelResponse(turn run.Turn, response *chat.Response) (run.Transition, error) {
	message := response.Message
	if message == nil {
		return run.Transition{}, fmt.Errorf("%w: model response has no finished assistant message", ErrInvalidModelResponse)
	}
	if steered(turn) {
		e.state.appendRecorded(*message)
		return e.requestModel(turn, nil)
	}
	return e.finishOrRetry(turn, Output{
		ModelResponse: response,
		ModelCalls:    e.state.ModelCallCount,
	}, []chat.Message{*message})
}

func (e *execution) complete(output Output) (run.Transition, error) {
	encoded, err := run.EncodePayload(output)
	if err != nil {
		if errors.Is(err, run.ErrPayloadTooLarge) {
			return run.Fail(FailureOutputTooLarge.Failure("final response exceeds the deliverable payload size limit"))
		}
		return run.Transition{}, err
	}
	return run.Complete(encoded)
}

func (e *execution) finishOrRetry(turn run.Turn, output Output, completionContext []chat.Message) (run.Transition, error) {
	decision, err := e.definition.output.decide(output.ModelResponse)
	if validate := e.definition.completionValidator; err == nil && decision.Accepted() && validate != nil {
		decision, err = validate(CompletionCandidate{
			workingContext: e.definition.output.project(e.state.WorkingContext.Input).view(),
			output:         output,
			artifacts:      e.state.ArtifactRecords,
		})
	}
	if err != nil {
		return run.Fail(FailureCompletionValidatorFailed.Failure(err.Error()))
	}
	if !decision.Valid() {
		return run.Fail(FailureCompletionDecisionInvalid.Failure("CompletionValidator returned an invalid decision"))
	}
	if decision.Accepted() {
		return e.complete(output)
	}
	e.state.appendRecorded(completionContext...)
	e.state.appendDeclared(chat.NewUserMessage(chat.NewTextPart(decision.Feedback())))
	return e.requestModel(turn, nil)
}

func (e *execution) advanceRound(ctx context.Context, turn run.Turn, round *toolCallRound) (run.Transition, error) {
	if len(round.Results) == len(round.calls) {
		e.state.ToolRound = nil
		return e.finishToolRound(turn, round)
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
		return run.Yield(effects)
	}
	round.Batch = callBatch{window: window}
	return e.scheduleCalls(ctx, turn, nil)
}

func (e *execution) finishToolRound(turn run.Turn, round *toolCallRound) (run.Transition, error) {
	results := make([]chat.ToolResult, len(round.Results))
	direct := !steered(turn)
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
		return e.finishOrRetry(turn, Output{
			DirectToolResults: results,
			ModelCalls:        e.state.ModelCallCount,
		}, completionContext)
	}
	e.state.appendRecorded(completionContext...)
	return e.requestModel(turn, nil)
}

type effectArrival struct {
	attempt
	position run.EffectPosition
}

func (e *execution) collectEffectResult(turn run.Turn, expected operation) (effectArrival, error) {
	var arrival effectArrival
	for _, message := range turn.Inbox.Messages() {
		completion, ok := message.(run.Completion)
		if !ok || completion.Effect != e.state.pending {
			return effectArrival{}, ErrInvalidProtocol
		}
		settled, err := e.definition.readDelivered(expected, completion.Outcome)
		if err != nil {
			return effectArrival{}, err
		}
		arrival.position, arrival.attempt = completion.Effect.Position(), settled
		e.state.pending, e.state.sent = run.EffectID{}, modelOperand{}
	}
	return arrival, nil
}

func (e *execution) scheduleCalls(ctx context.Context, turn run.Turn, effects []run.Effect) (run.Transition, error) {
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
		call := toolDispatch{Call: *calls[len(batch.Invocations)].ToolCall}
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
		return e.advanceRound(ctx, turn, round)
	}
	return run.Yield(effects, waits...)
}

func (e *execution) advanceCalls(ctx context.Context, turn run.Turn) (run.Transition, error) {
	round := e.state.ToolRound
	batch := &round.Batch
	var effects []run.Effect
	for _, message := range turn.Inbox.Messages() {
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
				return run.Fail(failure)
			}
		case run.Exit, run.StartRejection:
			if round.Delegates.Accept(message) < 0 {
				return run.Transition{}, ErrInvalidProtocol
			}
		case run.Signal:
			effect, err := batch.answer(value, turn.NextEffectID(effects), e.definition.tools)
			if err != nil {
				return run.Transition{}, err
			}
			effects = append(effects, effect)
		default:
			return run.Transition{}, ErrInvalidProtocol
		}
	}
	if round.Delegates.Len() > 0 {
		return e.followDelegates(ctx, turn)
	}
	return e.scheduleCalls(ctx, turn, effects)
}

func (e *execution) followDelegates(ctx context.Context, turn run.Turn) (run.Transition, error) {
	round := e.state.ToolRound
	if round.Delegates.Open() > 0 {
		return run.Yield(nil)
	}
	if err := round.finishDelegates(); err != nil {
		return run.Transition{}, err
	}
	return e.advanceRound(ctx, turn, round)
}
