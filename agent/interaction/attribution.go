package interaction

import (
	"github.com/Tangerg/scope/agent/run"
	"github.com/Tangerg/scope/core/chat"
)

// ToolAttribution identifies the model call proposal an Effect executes.
type ToolAttribution struct {
	reference         run.EffectID
	modelEffect       run.EffectID
	modelCallSequence uint64
	toolCallIndex     uint32
	toolCall          chat.ToolCall
}

// Reference is the Effect that first dispatched the call; a continuation of
// the call shares it.
func (t ToolAttribution) Reference() run.EffectID     { return t.reference }
func (t ToolAttribution) ModelEffectID() run.EffectID { return t.modelEffect }
func (t ToolAttribution) ModelCallSequence() uint64   { return t.modelCallSequence }
func (t ToolAttribution) ToolCallIndex() uint32       { return t.toolCallIndex }
func (t ToolAttribution) ToolCall() chat.ToolCall     { return t.toolCall }

// Valid reports whether t came from a HistoryProjection, which builds it only
// from a proposed call and the committed Effect that executes it.
func (t ToolAttribution) Valid() bool { return t.reference.Valid() }

// DelegateAttribution is the proposal a delegated child answers, whose
// Reference is the committed start of that child.
type DelegateAttribution struct {
	ToolAttribution
	processID run.ProcessID
}

func (d DelegateAttribution) ProcessID() run.ProcessID { return d.processID }
func (d DelegateAttribution) ChildKey() run.ChildKey   { key, _ := d.processID.Key(); return key }
