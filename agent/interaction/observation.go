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
// AppliedSteerSignalIDs identify the signals whose messages the call carries
// first. Annotation is the context preparer's committed note for the host.
// [HistoryProjection.ModelRequest] rebuilds the request from the history.
type ModelCallIntent struct {
	Sequence              uint64             `json:"model_call_sequence"`
	PreparedBy            run.EffectPosition `json:"prepared_by,omitzero"`
	AppliedSteerSignalIDs []run.SignalID     `json:"applied_steer_signal_ids,omitempty"`
	Annotation            run.Payload        `json:"annotation,omitzero"`
}

func (ModelCallIntent) dispatchIntent() {}

func (m ModelCallIntent) validate() error {
	if m.Sequence == 0 {
		return fmt.Errorf("%w: model call sequence is zero", ErrInvalidProtocol)
	}
	if !m.Annotation.IsZero() && !m.PreparedBy.Valid() {
		return fmt.Errorf("%w: model annotation without a preparation", ErrInvalidProtocol)
	}
	if len(m.AppliedSteerSignalIDs) > 0 {
		if err := validateSteerSignalIDs(m.AppliedSteerSignalIDs); err != nil {
			return fmt.Errorf("%w: model call applied steer SignalIDs: %w", ErrInvalidProtocol, err)
		}
	}
	return nil
}

// ToolCallIntent is the call a committed tool Effect dispatches.
// ContinuationOf is the Effect of the original call when this Effect resumes it
// with requested input, and zero for the original dispatch.
type ToolCallIntent struct {
	Call           chat.ToolCall
	ContinuationOf run.EffectID
}

func (ToolCallIntent) dispatchIntent() {}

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
		call := envelope.ToolCall
		intent := ToolCallIntent{Call: call.Call}
		if call.Resume != nil {
			intent.ContinuationOf = call.Resume.Reference
		}
		return intent, nil
	default:
		return PreparationIntent{Sequence: envelope.Preparation.Sequence}, nil
	}
}
