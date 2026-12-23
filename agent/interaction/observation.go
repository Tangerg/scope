package interaction

import (
	"fmt"

	"github.com/Tangerg/scope/agent/run"
	"github.com/Tangerg/scope/core/chat"
)

// DispatchIntent describes the declared operation of an Interaction dispatcher
// Effect. DecodeDispatchIntent returns a PreparationIntent, ModelCallIntent,
// or ToolCallIntent, each detached from the committed effect.
type DispatchIntent interface{ dispatchIntent() }

// PreparationIntent identifies the model call a context preparation serves.
type PreparationIntent struct{ Sequence uint64 }

func (PreparationIntent) dispatchIntent() {}

// ModelCallIntent identifies one model call. The committed sequence
// preserves child identity even in a filtered history. PreparedBy identifies
// the preparation within the same process, or is zero if none was applied.
// Annotation is the context preparer's committed note for the host.
// [HistoryProjection.ModelCalls] rebuilds the request from the history.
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

// ToolCallIntent is the call a committed tool Effect dispatches.
// ModelCallSequence and ToolCallIndex name its place in the model responses of
// the process, where a provider's call ID may repeat. ContinuationOf is the
// Effect of the original call when this Effect resumes it with requested
// input, and zero for the original dispatch.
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

// DecodeDispatchIntent decodes the one declared operation. Framework effects
// do not use this protocol and return a nil intent.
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
