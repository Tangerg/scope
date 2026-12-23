package interaction

import (
	"github.com/Tangerg/scope/agent/run"
	"github.com/Tangerg/scope/core/chat"
)

// ToolAttribution identifies the proposed call a tool Effect runs.
type ToolAttribution struct {
	reference   run.EffectID
	modelEffect run.EffectID
	proposed    ToolCallIntent
}

// Reference is the Effect that started the call. Continuations of the call
// share it.
func (t ToolAttribution) Reference() run.EffectID     { return t.reference }
func (t ToolAttribution) ModelEffectID() run.EffectID { return t.modelEffect }
func (t ToolAttribution) ModelCallSequence() uint64   { return t.proposed.ModelCallSequence }
func (t ToolAttribution) ToolCallIndex() uint32       { return t.proposed.ToolCallIndex }
func (t ToolAttribution) ToolCall() chat.ToolCall     { return t.proposed.Call }

func (t ToolAttribution) Valid() bool { return t.reference.Valid() }

// DelegateAttribution identifies the proposed call a delegated child answers.
// Its Reference is the Effect that started the child.
type DelegateAttribution struct {
	ToolAttribution
	processID run.ProcessID
}

func (d DelegateAttribution) ProcessID() run.ProcessID { return d.processID }
func (d DelegateAttribution) ChildKey() run.ChildKey   { key, _ := d.processID.Key(); return key }
