package interaction

import (
	"context"
	"fmt"
	"math"

	"github.com/Tangerg/scope/agent/run"
	"github.com/Tangerg/scope/core/chat"
)

type phase uint8

const (
	phaseReadyModel phase = iota
	phaseAwaitingModel
	phaseAwaitingContext
	phaseAwaitingCalls
)

type contextPreparation struct {
	offer  modelRequest
	Steers []run.SignalID `json:"steers,omitempty"`
}

type modelOperand struct {
	request *chat.Request
	steers  []run.SignalID
}

type executionRecord struct {
	Conversation messageChange `json:"conversation"`
	executionProgress
}

func (e executionRecord) restore(ctx context.Context, d *definition, input Input) (executionState, error) {
	messages, err := e.Conversation.apply(input.Messages)
	if err != nil {
		return executionState{}, err
	}
	state := executionState{
		executionProgress: e.executionProgress,
		initial:           input.Messages,
		WorkingContext:    Input{Messages: messages, Options: input.Options},
	}
	declared := state.WorkingContext
	switch state.phase() {
	case phaseAwaitingContext:
		next, err := state.nextModelRequest()
		if err != nil {
			return executionState{}, err
		}
		if state.Preparation.offer, err = next.applyPolicy(d); err != nil {
			return executionState{}, err
		}
		declared = state.Preparation.offer.context
	case phaseAwaitingCalls:
		if err := state.ToolRound.restore(ctx, d.tools, state.ModelCallCount, messages); err != nil {
			return executionState{}, err
		}
	}
	state.recorded = declaredContext(d, declared)
	return state, nil
}

type executionProgress struct {
	Preparation     *contextPreparation `json:"preparation,omitzero"`
	ModelCallCount  uint64              `json:"model_call_count" jsonwire:"required"`
	ToolRound       *toolRound          `json:"tool_round,omitzero"`
	ArtifactRecords []artifactRecord    `json:"artifact_records,omitempty"`
}

type executionState struct {
	executionProgress
	initial        []chat.Message
	WorkingContext Input
	sent           modelOperand
	recorded       recordedContext
}

func (e executionState) phase() phase {
	switch {
	case e.Preparation != nil:
		return phaseAwaitingContext
	case e.ToolRound == nil && e.ModelCallCount == 0:
		return phaseReadyModel
	case e.ToolRound == nil:
		return phaseAwaitingModel
	default:
		return phaseAwaitingCalls
	}
}

type artifactRecord struct {
	ModelCallSequence uint64      `json:"model_call_sequence"`
	ToolCallID        string      `json:"tool_call_id"`
	DelegateName      string      `json:"delegate_name"`
	Output            run.Payload `json:"output"`
}

func (e *executionState) nextModelRequest() (modelRequest, error) {
	if e.ModelCallCount == math.MaxUint64 {
		return modelRequest{}, run.ErrCounterExhausted
	}
	return modelRequest{sequence: e.ModelCallCount + 1, context: e.WorkingContext}, nil
}

func (e *executionState) append(messages ...chat.Message) {
	e.WorkingContext.Messages = append(e.WorkingContext.Messages, messages...)
	e.recorded.messages = append(e.recorded.messages, messages...)
}

func (e *executionState) correct(correction string, message chat.Message) {
	e.append(message)
	e.recorded.correction = correction
}

func (e *executionState) steer(inbox run.Inbox) ([]run.SignalID, error) {
	var ids []run.SignalID
	for signal := range inbox.Signals() {
		messages, err := steerMessages(signal)
		if err != nil {
			return nil, err
		}
		e.append(messages...)
		ids = append(ids, signal.ID())
	}
	return ids, nil
}

func (e *executionState) recordArtifacts(definition *definition, round *toolRound) error {
	if definition.completionValidator == nil {
		return nil
	}
	for index, call := range round.proposed {
		result := round.Calls[index].Result
		if call.child == nil || result.Disposition != ResultSucceeded {
			continue
		}
		output, err := run.ParsePayload(result.Output.Details)
		if err != nil {
			return fmt.Errorf("%w: Delegate result output: %w", ErrInvalidProtocol, err)
		}
		e.ArtifactRecords = append(e.ArtifactRecords, artifactRecord{
			ModelCallSequence: call.ModelCallSequence, ToolCallID: call.Call.ID, DelegateName: call.Call.Name, Output: output,
		})
	}
	return nil
}

func (e executionState) snapshot() (run.ExecutionState, error) {
	return run.NewExecutionState(executionStateKind, executionRecord{
		Conversation:      changeMessages(e.initial, e.WorkingContext.Messages),
		executionProgress: e.executionProgress,
	})
}

func cloneMessages(messages []chat.Message) []chat.Message {
	cloned := make([]chat.Message, len(messages))
	for index := range messages {
		cloned[index] = messages[index].Clone()
	}
	return cloned
}
