package interaction

import (
	"github.com/Tangerg/scope/agent/run"
	"github.com/Tangerg/scope/core/chat"
)

// ModelCall is one model call of a history. Request is what the Interaction
// sent. Settlement is the last outcome, or nil while there is none.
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

// ToolCall is one tool Effect of a history: the dispatch of a proposed call or
// a continuation of it. Settlement is the last outcome, or nil while there is
// none. A call to a Delegate starts a child instead; see
// [HistoryProjection.DelegateAttributions].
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

// Outcome returns the outcome of Settlement, or ToolOutcomeInvalid without one.
func (t ToolCall) Outcome() ToolOutcome {
	if t.Settlement == nil {
		return ToolOutcomeInvalid
	}
	return t.Settlement.Outcome
}
