package interaction

import (
	"context"
	"errors"
	"fmt"
	"math"
	"slices"

	"github.com/Tangerg/scope/agent/internal/strategy/awaited"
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

type executionProgress struct {
	Preparation     *contextPreparation `json:"preparation,omitzero"`
	ModelCallCount  uint64              `json:"model_call_count" jsonwire:"required"`
	ToolRound       *toolRound          `json:"tool_round,omitzero"`
	ArtifactRecords []artifactRecord    `json:"artifact_records,omitempty"`
}

type executionState struct {
	executionProgress
	initial        []chat.Message
	WorkingContext workingContext

	pending run.EffectID
	sent    modelOperand

	recorded recordedContext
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

func (a artifactRecord) validate(definition *definition, settledModelCalls uint64) error {
	delegate, found := definition.tools.delegate(a.DelegateName)
	if a.ModelCallSequence == 0 || a.ModelCallSequence > settledModelCalls || a.ToolCallID == "" || !found {
		return errors.New("invalid identity")
	}
	if _, err := delegate.child.Program.Descriptor().AdmitOutput(a.Output); err != nil {
		return fmt.Errorf("violates Delegate output contract: %w", err)
	}
	return nil
}

func (a artifactRecord) follows(previous artifactRecord) bool {
	return a.ModelCallSequence >= previous.ModelCallSequence
}

func (e *executionState) nextModelRequest() (modelRequest, error) {
	if e.ModelCallCount == math.MaxUint64 {
		return modelRequest{}, run.ErrCounterExhausted
	}
	return modelRequest{sequence: e.ModelCallCount + 1, context: e.WorkingContext}, nil
}

func (e *executionState) restore(ctx context.Context, definition *definition, point run.RestorePoint) error {
	if !definition.maxModelCalls.Allows(e.ModelCallCount) {
		return fmt.Errorf("%w: model call count exceeds configured limit", ErrInvalidExecutionState)
	}
	if err := e.WorkingContext.admit(definition); err != nil {
		return fmt.Errorf("%w: WorkingContext: %w", ErrInvalidExecutionState, err)
	}
	if err := e.validateArtifacts(ctx, definition); err != nil {
		return err
	}
	e.recorded = recordedContext{messages: e.WorkingContext.Messages, visible: e.WorkingContext.visible, offered: true}
	switch e.phase() {
	case phaseAwaitingContext:
		if !definition.preparesContext || e.ToolRound != nil || !definition.maxModelCalls.Allows(e.ModelCallCount, 1) {
			return ErrInvalidExecutionState
		}
		if slices.ContainsFunc(e.Preparation.Steers, func(id run.SignalID) bool { return !id.Valid() }) {
			return fmt.Errorf("%w: a pending steer has no ID", ErrInvalidExecutionState)
		}
		call, err := e.nextModelRequest()
		if err != nil {
			return fmt.Errorf("%w: %w", ErrInvalidExecutionState, err)
		}
		e.Preparation.offer, err = call.applyPolicy(definition)
		if err != nil {
			return fmt.Errorf("%w: pending context: %w", ErrInvalidExecutionState, err)
		}
		offered := e.Preparation.offer.context
		e.recorded = recordedContext{messages: offered.Messages, visible: offered.visible, offered: true}
		fallthrough
	case phaseAwaitingModel:
		id, err := awaited.Single(point, ErrInvalidExecutionState)
		e.pending = id
		return err
	case phaseAwaitingCalls:
		if e.ModelCallCount == 0 {
			return fmt.Errorf("%w: a tool round requires a model call", ErrInvalidExecutionState)
		}
		return e.ToolRound.restore(ctx, definition, e.ModelCallCount, e.WorkingContext.visible, point)
	default:
		return fmt.Errorf("%w: no operation is in flight", ErrInvalidExecutionState)
	}
}

func (e *executionState) appendRecorded(messages ...chat.Message) {
	e.WorkingContext.append(messages...)
	e.recorded.messages = append(e.recorded.messages, messages...)
}

func (e *executionState) appendDeclared(messages ...chat.Message) {
	e.WorkingContext.Messages = slices.Clip(e.WorkingContext.Messages)
	e.WorkingContext.append(messages...)
}

func (e *executionState) steer(inbox run.Inbox) ([]run.SignalID, error) {
	var ids []run.SignalID
	for signal := range inbox.Signals() {
		messages, err := steerMessages(signal)
		if err != nil {
			return nil, err
		}
		e.appendRecorded(messages...)
		ids = append(ids, signal.ID())
	}
	return ids, nil
}

func (e executionState) settledModelCalls() uint64 {
	if e.ModelCallCount == 0 || e.Preparation != nil {
		return e.ModelCallCount
	}
	return e.ModelCallCount - 1
}

func (e executionState) validateArtifacts(ctx context.Context, definition *definition) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if definition.completionValidator == nil && len(e.ArtifactRecords) > 0 {
		return fmt.Errorf("%w: artifacts require a completion validator", ErrInvalidExecutionState)
	}
	type artifactIdentity struct {
		modelCallSequence uint64
		toolCallID        string
	}
	seen := make(map[artifactIdentity]struct{}, len(e.ArtifactRecords))
	settled := e.settledModelCalls()
	for index, artifact := range e.ArtifactRecords {
		if err := ctx.Err(); err != nil {
			return err
		}
		if err := artifact.validate(definition, settled); err != nil {
			return fmt.Errorf("%w: artifact %d %w", ErrInvalidExecutionState, index, err)
		}
		if index > 0 && !artifact.follows(e.ArtifactRecords[index-1]) {
			return fmt.Errorf("%w: artifacts are not in model-call order", ErrInvalidExecutionState)
		}
		identity := artifactIdentity{modelCallSequence: artifact.ModelCallSequence, toolCallID: artifact.ToolCallID}
		if _, duplicate := seen[identity]; duplicate {
			return fmt.Errorf("%w: duplicate artifact ToolCall identity", ErrInvalidExecutionState)
		}
		seen[identity] = struct{}{}
	}
	return ctx.Err()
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
			return fmt.Errorf("%w: Delegate result output: %w", ErrInvalidExecutionState, err)
		}
		e.ArtifactRecords = append(e.ArtifactRecords, artifactRecord{
			ModelCallSequence: e.ModelCallCount, ToolCallID: call.ID, DelegateName: call.Name, Output: output,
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
