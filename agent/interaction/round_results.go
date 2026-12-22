package interaction

import (
	"slices"

	"github.com/Tangerg/scope/agent/internal/enum"
	"github.com/Tangerg/scope/agent/run"
	"github.com/Tangerg/scope/core/chat"
)

type ResultDisposition string

const (
	ResultInvalid   ResultDisposition = ""
	ResultSucceeded ResultDisposition = "succeeded"
	ResultFailed    ResultDisposition = "failed"
	ResultRejected  ResultDisposition = "rejected"
)

func (r ResultDisposition) Valid() bool {
	return r == ResultSucceeded || r == ResultFailed || r == ResultRejected
}

func (r ResultDisposition) String() string { return enum.String(r) }

// A sparse round preserves the provider's indexes. Missing outcomes never
// authorize retry, and an input request does not establish a final result.
type RoundResults struct {
	model    run.EffectID
	sequence uint64
	proposal *chat.Message
	calls    []roundCall
}

// A committed intent gives a proposed call its reference before the outcome is
// known. A refused proposal leaves every call without one.
type roundCall struct {
	chat.ToolCall
	reference run.EffectID
	result    *toolCallResult
}

func (r RoundResults) ProcessID() run.ProcessID    { return r.model.Process }
func (r RoundResults) ModelEffectID() run.EffectID { return r.model }
func (r RoundResults) ModelCallSequence() uint64   { return r.sequence }
func (r RoundResults) CallCount() uint32           { return uint32(len(r.calls)) }

func (r RoundResults) Reference(index uint32) (run.EffectID, bool) {
	if uint64(index) >= uint64(len(r.calls)) {
		return run.EffectID{}, false
	}
	reference := r.calls[index].reference
	return reference, reference.Valid()
}

func (r RoundResults) Complete() bool {
	return len(r.calls) > 0 && !slices.ContainsFunc(r.calls, func(c roundCall) bool { return c.result == nil })
}

func (r RoundResults) settled() bool {
	return slices.ContainsFunc(r.calls, func(c roundCall) bool { return c.result != nil })
}

func (r RoundResults) toolMessage() chat.Message {
	results := make([]chat.ToolResult, len(r.calls))
	for index, call := range r.calls {
		results[index] = call.result.toolResult(call.ToolCall)
	}
	return chat.NewToolMessage(results...)
}

func (r RoundResults) Entries() []ResultEntry {
	var entries []ResultEntry
	for index, call := range r.calls {
		if call.result == nil {
			continue
		}
		entries = append(entries, ResultEntry{
			Reference: call.reference, ToolCallIndex: uint32(index), Call: call.ToolCall,
			Result: call.result.toolResult(call.ToolCall).Clone(), Disposition: call.result.Disposition,
		})
	}
	return entries
}

type ResultEntry struct {
	Reference     run.EffectID      `json:"reference"`
	ToolCallIndex uint32            `json:"tool_call_index"`
	Call          chat.ToolCall     `json:"call"`
	Result        chat.ToolResult   `json:"result"`
	Disposition   ResultDisposition `json:"disposition"`
}
