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

// phase names the next protocol step. It is derived from the recovery facts
// and never stored, so no persisted marker can disagree with them.
type phase uint8

const (
	phaseReadyModel phase = iota
	phaseAwaitingModel
	phaseAwaitingContext
	phaseAwaitingCalls
)

type contextPreparation struct {
	// The policy projection is reproducible from WorkingContext. Keep the
	// original conversation for steering that invalidates this preparation.
	offer   modelRequest
	Applied []run.SignalID `json:"applied,omitempty"`
}

// executionRecord is the complete Strategy-owned recovery state. The process
// input owns the options and the messages the conversation started from; the
// Program owns Tools.
type executionRecord struct {
	Conversation messageChange `json:"conversation"`
	executionProgress
}

// executionProgress is what a Step decided besides the conversation. ToolRound
// owns each pending round.
type executionProgress struct {
	Preparation     *contextPreparation `json:"preparation,omitzero"`
	ModelCallCount  uint64              `json:"model_call_count" jsonwire:"required"`
	ToolRound       *toolCallRound      `json:"tool_round,omitzero"`
	PendingSteer    *steerBatch         `json:"pending_steer,omitzero"`
	ArtifactRecords []artifactRecord    `json:"artifact_records,omitempty"`
}

type executionState struct {
	executionProgress
	// initial is the message list the process input declares.
	initial        []chat.Message
	WorkingContext workingContext

	// A model call or its preparation can span several steering Steps. Only the
	// kernel persists its identity, and only this process holds what it sent.
	pending run.EffectID
	sent    *chat.Request

	recorded recordedContext
}

// phase relies on every model request advancing ModelCallCount in the Step
// that emits it: without a round, a counted call is in flight.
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

func (a artifactRecord) validate(definition *definition, modelCallCount uint64) error {
	delegate, found := definition.delegate(a.DelegateName)
	if a.ModelCallSequence == 0 || a.ModelCallSequence > modelCallCount || a.ToolCallID == "" || !found {
		return errors.New("invalid identity")
	}
	if _, err := delegate.child.Program.Descriptor().AdmitOutput(a.Output); err != nil {
		return fmt.Errorf("violates Delegate output contract: %w", err)
	}
	return nil
}

// follows keeps records in model-call order; within one model call the slice
// keeps the ToolCall order in which the round recorded them.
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
	if e.PendingSteer != nil {
		if err := e.PendingSteer.validate(); err != nil {
			return fmt.Errorf("%w: pending steer: %w", ErrInvalidExecutionState, err)
		}
	}
	if err := e.validateArtifacts(ctx, definition); err != nil {
		return err
	}
	e.recorded = recordedContext{messages: e.WorkingContext.Messages, visible: e.WorkingContext.visible, offered: true}
	switch e.phase() {
	case phaseAwaitingContext:
		if definition.preparationTrigger == nil || e.ToolRound != nil || !definition.maxModelCalls.Allows(e.ModelCallCount, 1) {
			return ErrInvalidExecutionState
		}
		if len(e.Preparation.Applied) > 0 {
			if err := validateSteerSignalIDs(e.Preparation.Applied); err != nil {
				return err
			}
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

// addSteer queues steering collected from delivered Signals. Collection
// validated each message, and the Runtime admits a SignalID once per Process,
// so the merged batch needs no further check; Restore validates a stored one.
func (e *executionState) addSteer(batch steerBatch) {
	if batch.empty() {
		return
	}
	if e.PendingSteer == nil {
		e.PendingSteer = &batch
		return
	}
	e.PendingSteer.Messages = append(e.PendingSteer.Messages, batch.Messages...)
	e.PendingSteer.SignalIDs = append(e.PendingSteer.SignalIDs, batch.SignalIDs...)
}

// appendRecorded adds messages that the log holds as settlements or signals,
// so the next dispatch only counts them.
func (e *executionState) appendRecorded(messages ...chat.Message) {
	e.WorkingContext.append(messages...)
	e.recorded.messages = append(e.recorded.messages, messages...)
}

// appendDeclared adds messages that only the next dispatch can record. It
// leaves the array the two conversations share to the recorded one.
func (e *executionState) appendDeclared(messages ...chat.Message) {
	e.WorkingContext.Messages = slices.Clip(e.WorkingContext.Messages)
	e.WorkingContext.append(messages...)
}

func (e *executionState) applyPendingSteer() []run.SignalID {
	if e.PendingSteer == nil {
		return nil
	}
	e.appendRecorded(e.PendingSteer.Messages...)
	appliedSignalIDs := e.PendingSteer.SignalIDs
	e.PendingSteer = nil
	return appliedSignalIDs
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
	// ModelCallCount advances at dispatch. Only preparation for the next
	// call leaves the most recently counted round fully settled.
	latest := e.ModelCallCount
	if latest > 0 && e.Preparation == nil {
		latest--
	}
	for index, artifact := range e.ArtifactRecords {
		if err := ctx.Err(); err != nil {
			return err
		}
		if err := artifact.validate(definition, latest); err != nil {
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

// Only a CompletionValidator consumes Delegate evidence beyond the current round.
func (e *executionState) recordArtifacts(definition *definition, round *toolCallRound) error {
	if definition.completionValidator == nil {
		return nil
	}
	for index, result := range round.Results {
		call := round.calls[index]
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
