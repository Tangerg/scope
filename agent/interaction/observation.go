package interaction

import (
	"fmt"

	"github.com/Tangerg/scope/agent/run"
	"github.com/Tangerg/scope/core/chat"
)

// DispatchIntent is what an interaction Effect asks its dispatcher to do: a
// [PreparationIntent], a [ModelCallIntent], or a [ToolCallIntent].
type DispatchIntent interface{ dispatchIntent() }

// PreparationIntent identifies the model call whose context is prepared.
type PreparationIntent struct{ Sequence uint64 }

func (PreparationIntent) dispatchIntent() {}

// ModelCallIntent identifies one model call. Sequence counts the model calls of
// the process from one. PreparedBy is the preparation the call uses, zero
// without one, and Annotation is what that preparation left for the Host.
// [HistoryProjection.ModelCalls] has the request.
type ModelCallIntent struct {
	Sequence   uint64             `json:"model_call_sequence"`
	PreparedBy run.EffectPosition `json:"prepared_by,omitzero"`
	Annotation run.Payload        `json:"annotation,omitzero"`
}

func (ModelCallIntent) dispatchIntent() {}

func (m ModelCallIntent) validate() error {
	if m.Sequence == 0 {
		return fmt.Errorf("%w: model call sequence is zero", ErrInvalidProtocol)
	}
	if m.Annotation.Valid() && !m.PreparedBy.Valid() {
		return fmt.Errorf("%w: model annotation without a preparation", ErrInvalidProtocol)
	}
	return nil
}

// ToolCallIntent identifies the tool call an Effect runs. ModelCallSequence and
// ToolCallIndex locate the call in the model responses of its process, where a
// provider may repeat a call ID. ContinuationOf is the Effect that started the
// call when this Effect resumes it with input, and zero otherwise.
type ToolCallIntent struct {
	ModelCallSequence uint64        `json:"model_call_sequence"`
	ToolCallIndex     uint32        `json:"tool_call_index"`
	Call              chat.ToolCall `json:"call"`
	ContinuationOf    run.EffectID  `json:"continuation_of,omitzero"`
}

func (ToolCallIntent) dispatchIntent() {}

func (t ToolCallIntent) validate() error {
	if t.ModelCallSequence == 0 {
		return fmt.Errorf("%w: model call sequence is zero", ErrInvalidProtocol)
	}
	if err := t.Call.Validate(); err != nil {
		return fmt.Errorf("%w: tool_call: %w", ErrInvalidProtocol, err)
	}
	return nil
}

func toolCallIntents(sequence uint64, response *chat.Message) []ToolCallIntent {
	if response == nil {
		return nil
	}
	calls := response.ToolCalls()
	intents := make([]ToolCallIntent, len(calls))
	for index, call := range calls {
		intents[index] = ToolCallIntent{ModelCallSequence: sequence, ToolCallIndex: uint32(index), Call: call}
	}
	return intents
}

// DecodeDispatchIntent returns what effect asks for, or nil for an Effect that
// has no dispatcher, such as a child start.
func DecodeDispatchIntent(effect run.Effect) (DispatchIntent, error) {
	if effect.Target() != run.EffectTargetDispatcher {
		return nil, nil
	}
	envelope, err := decodeEffect(effect.Payload())
	if err != nil {
		return nil, err
	}
	switch {
	case envelope.ModelCall != nil:
		return envelope.ModelCall.ModelCallIntent, nil
	case envelope.ToolCall != nil:
		return envelope.ToolCall.ToolCallIntent, nil
	default:
		return PreparationIntent{Sequence: envelope.Preparation.Sequence}, nil
	}
}
