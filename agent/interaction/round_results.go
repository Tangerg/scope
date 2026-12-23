package interaction

import (
	"slices"
	"sort"

	"github.com/Tangerg/scope/agent/internal/enum"
	"github.com/Tangerg/scope/agent/run"
	"github.com/Tangerg/scope/core/chat"
	"github.com/Tangerg/scope/core/tool"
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

// RoundResults holds the results of the calls of one model response, in the
// order of the calls. A call without a result may have run.
type RoundResults struct {
	model    run.EffectID
	sequence uint64
	calls    []roundCall
}

func (r RoundResults) ProcessID() run.ProcessID    { return r.model.Process }
func (r RoundResults) ModelEffectID() run.EffectID { return r.model }
func (r RoundResults) ModelCallSequence() uint64   { return r.sequence }
func (r RoundResults) CallCount() uint32           { return uint32(len(r.calls)) }

// Reference returns the Effect that started the call at index, or false for a
// call that was rejected or has not started.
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

func (r RoundResults) started() int {
	return sort.Search(len(r.calls), func(index int) bool { return !r.calls[index].reference.Valid() })
}

func (r RoundResults) reject(reason string) {
	for index := range r.calls {
		r.calls[index].result = new(rejectedCallResult(reason))
	}
}

func (r RoundResults) toolMessage() chat.Message {
	results := make([]chat.ToolResult, len(r.calls))
	for index, call := range r.calls {
		results[index] = call.answer()
	}
	return chat.NewToolMessage(results...)
}

func (r RoundResults) Entries() []ResultEntry {
	var entries []ResultEntry
	for _, call := range r.calls {
		if call.result == nil {
			continue
		}
		entries = append(entries, ResultEntry{
			Reference: call.reference, ToolCallIndex: call.ToolCallIndex, Call: call.Call,
			Result: call.answer().Clone(), Disposition: call.result.Disposition,
		})
	}
	return entries
}

type roundCall struct {
	ToolCallIntent
	reference run.EffectID
	result    *toolCallResult
}

func (r roundCall) answer() chat.ToolResult {
	switch {
	case r.result != nil:
		return r.result.toolResult(r.Call)
	case r.reference.Valid():
		return failedCallResult(tool.NewTextOutput("tool call has no recorded result; it may have taken effect")).toolResult(r.Call)
	default:
		return rejectedCallResult("tool call was not executed").toolResult(r.Call)
	}
}

// ResultEntry is a call with its result. Reference is zero for a call the
// Interaction rejected.
type ResultEntry struct {
	Reference     run.EffectID      `json:"reference,omitzero"`
	ToolCallIndex uint32            `json:"tool_call_index"`
	Call          chat.ToolCall     `json:"call"`
	Result        chat.ToolResult   `json:"result"`
	Disposition   ResultDisposition `json:"disposition"`
}
