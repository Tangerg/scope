package interaction

import (
	"github.com/Tangerg/scope/agent/run"
	"github.com/Tangerg/scope/core/chat"
)

// ModelCall is one model call a history committed. Request is what the model
// was sent; Settlement is the last outcome, or nil while the call has none.
type ModelCall struct {
	EffectID run.EffectID `json:"effect_id"`
	ModelCallIntent
	Request    *chat.Request    `json:"request"`
	Settlement *ModelSettlement `json:"settlement,omitzero"`
}

func (m ModelCall) Clone() ModelCall {
	m.Request = m.Request.Clone()
	if m.Settlement != nil {
		m.Settlement = new(m.Settlement.Clone())
	}
	return m
}

// ToolCall is one Tool Effect a history committed: the original dispatch of a
// proposed call, or one continuation of it. Settlement is the last outcome, or
// nil while the Effect has none. A call to a Delegate starts a child instead;
// see [HistoryProjection.DelegateAttributions].
type ToolCall struct {
	EffectID run.EffectID `json:"effect_id"`
	ToolCallIntent
	Settlement *ToolSettlement `json:"settlement,omitzero"`
}

func (t ToolCall) Clone() ToolCall {
	if t.Settlement != nil {
		t.Settlement = new(t.Settlement.Clone())
	}
	return t
}

// Outcome is the committed classification of the call, or ToolOutcomeInvalid
// while it has no settlement.
func (t ToolCall) Outcome() ToolOutcome {
	if t.Settlement == nil {
		return ToolOutcomeInvalid
	}
	return t.Settlement.Outcome
}
