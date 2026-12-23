package interaction

import (
	"context"
	"errors"
	"fmt"
	"slices"

	"github.com/Tangerg/scope/agent/internal/strategy/child"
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
	default:
		return e.advanceCalls(ctx, turn)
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

func (e *execution) Operand(run.EffectID) any {
	switch {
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
	transition, err := e.declareModelCall(slices.Concat(superseded, consumed))
	if err != nil {
		return run.Transition{}, err
	}
	return transition.ConsumeSignals(consumed...)
}

func (e *execution) declareModelCall(steers []run.SignalID) (run.Transition, error) {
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
		return e.emitPreparation(request, steers)
	}
	return e.emitModel(request, modelOperand{request: sent, steers: steers}, ModelCallIntent{})
}

func (e *execution) emitModel(request modelRequest, sent modelOperand, intent ModelCallIntent) (run.Transition, error) {
	intent.Sequence = request.sequence
	effect, err := effectEnvelope{ModelCall: &modelDispatch{
		ModelCallIntent: intent, Context: e.state.recorded.declare(e.definition, request.context),
	}}.effect(unrepeatable)
	if err != nil {
		return run.Transition{}, err
	}
	e.state.WorkingContext, e.state.sent = request.context, sent
	e.state.ModelCallCount = request.sequence
	return run.Yield([]run.Effect{effect})
}

func (e *execution) emitPreparation(request modelRequest, steers []run.SignalID) (run.Transition, error) {
	effect, err := effectEnvelope{Preparation: &preparationDispatch{
		Sequence: request.sequence, Context: e.state.recorded.declare(e.definition, request.context),
	}}.effect(unrepeatable)
	if err != nil {
		return run.Transition{}, err
	}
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
	return e.emitModel(request, modelOperand{request: request.offer(e.definition, once), steers: pending.Steers}, ModelCallIntent{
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
	e.state.sent = modelOperand{}
	response := arrival.result.ModelResult
	calls := newProposal(e.state.ModelCallCount, response.Message)
	if len(calls) == 0 {
		return e.acceptFinalModelResponse(turn, response)
	}
	var rejection string
	switch response.FinishReason {
	case chat.FinishReasonToolCalls:
		rejection, err = calls.admit(ctx, e.definition.tools, e.state.WorkingContext.Messages)
		if err != nil {
			return run.Transition{}, err
		}
	case chat.FinishReasonLength:
		rejection = "tool call was not executed because model output reached its token limit; emit the complete call again"
	default:
		return run.Fail(FailureToolCallsNotCompleted.Failure(fmt.Sprintf("model output ended with %q; tool calls were not executed", response.FinishReason)))
	}
	if rejection != "" {
		e.state.append(*response.Message)
		e.state.correct(rejection, calls.rejected(rejection))
		return e.requestModel(turn, nil)
	}
	e.state.ToolRound = newToolRound(response, calls)
	return e.advanceRound(ctx, turn, nil)
}

func (e *execution) acceptFinalModelResponse(turn run.Turn, response *chat.Response) (run.Transition, error) {
	message := response.Message
	if message == nil {
		return run.Transition{}, fmt.Errorf("%w: model response has no finished assistant message", ErrInvalidModelResponse)
	}
	if steered(turn) {
		e.state.append(*message)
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
			workingContext: e.definition.output.project(e.state.WorkingContext).view(),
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
	e.state.append(completionContext...)
	e.state.correct(decision.Feedback(), correctionMessage(decision.Feedback()))
	return e.requestModel(turn, nil)
}

func (e *execution) advanceRound(ctx context.Context, turn run.Turn, effects []run.Effect) (run.Transition, error) {
	round := e.state.ToolRound
	effects, err := round.start(ctx, turn, effects, e.definition.tools)
	if err != nil {
		return run.Transition{}, err
	}
	if round.finished() {
		e.state.ToolRound = nil
		return e.finishToolRound(turn, round)
	}
	waits, err := round.waits()
	if err != nil {
		return run.Transition{}, err
	}
	return run.Yield(effects, waits...)
}

func (e *execution) finishToolRound(turn run.Turn, round *toolRound) (run.Transition, error) {
	results := make([]chat.ToolResult, len(round.Calls))
	direct := !steered(turn)
	for index, call := range round.proposed {
		result := round.Calls[index].Result
		results[index] = result.toolResult(call.Call)
		direct = direct && result.Disposition == ResultSucceeded && e.definition.tools.completesDirectly(call.Call.Name)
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
	e.state.append(completionContext...)
	return e.requestModel(turn, nil)
}

type effectArrival struct {
	attempt
	position run.EffectPosition
}

func (e *execution) collectEffectResult(turn run.Turn, expected operation) (effectArrival, error) {
	messages := turn.Inbox.Messages()
	if len(messages) == 0 {
		return effectArrival{}, nil
	}
	completion, ok := messages[0].(run.Completion)
	if !ok || len(messages) > 1 {
		return effectArrival{}, ErrInvalidProtocol
	}
	settled, err := e.definition.readDelivered(expected, completion.Outcome)
	if err != nil {
		return effectArrival{}, err
	}
	return effectArrival{attempt: settled, position: completion.Effect.Position()}, nil
}

func (e *execution) advanceCalls(ctx context.Context, turn run.Turn) (run.Transition, error) {
	round := e.state.ToolRound
	var effects []run.Effect
	for _, message := range turn.Inbox.Messages() {
		var err error
		switch value := message.(type) {
		case run.Completion:
			var failure run.Failure
			if failure, err = round.settle(value, e.definition); failure.Valid() {
				return run.Fail(failure)
			}
		case run.Exit:
			err = round.answer(turn.Process, value.Child, child.Exited(value.Termination))
		case run.StartRejection:
			err = round.answer(turn.Process, value.Child, child.Rejected(value.Failure))
		case run.Signal:
			var resumed run.Effect
			resumed, err = round.resume(value, turn.NextEffectID(effects), e.definition.tools)
			effects = append(effects, resumed)
		default:
			err = ErrInvalidProtocol
		}
		if err != nil {
			return run.Transition{}, err
		}
	}
	return e.advanceRound(ctx, turn, effects)
}
