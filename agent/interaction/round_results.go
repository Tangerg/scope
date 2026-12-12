package interaction

import (
	"bytes"
	"encoding/json"
	jsonv2 "encoding/json/v2"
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
	calls    []chat.ToolCall
	proposal *chat.Message
	claims   []roundClaim
	data     json.RawMessage
}

// A committed intent claims its proposal index before the outcome is known.
type roundClaim struct {
	reference run.EffectID
	result    *toolCallResult
}

func (r RoundResults) ProcessID() run.ProcessID    { return r.model.Process }
func (r RoundResults) ModelEffectID() run.EffectID { return r.model }
func (r RoundResults) ModelCallSequence() uint64   { return r.sequence }
func (r RoundResults) CallCount() uint32           { return uint32(len(r.calls)) }

func (r RoundResults) Reference(index uint32) (run.EffectID, bool) {
	if uint64(index) >= uint64(len(r.claims)) {
		return run.EffectID{}, false
	}
	return r.claims[index].reference, true
}

func (r RoundResults) Complete() bool {
	return len(r.calls) > 0 && len(r.claims) == len(r.calls) && !slices.ContainsFunc(r.claims, func(c roundClaim) bool { return c.result == nil })
}

func (r RoundResults) JSON() json.RawMessage { return bytes.Clone(r.data) }
func (r RoundResults) Digest() run.Digest    { return run.ComputeDigest(r.data) }

func (r RoundResults) Entries() []ResultEntry {
	entries := r.entries()
	for index := range entries {
		entries[index].Result = entries[index].Result.Clone()
	}
	return entries
}

func (r RoundResults) entries() []ResultEntry {
	var entries []ResultEntry
	for index, claim := range r.claims {
		if claim.result == nil {
			continue
		}
		call := r.calls[index]
		entries = append(entries, ResultEntry{
			Reference: claim.reference, ToolCallIndex: uint32(index), Call: call,
			Result: claim.result.toolResult(call), Disposition: claim.result.Disposition,
		})
	}
	return entries
}

// Once every call has settled, neither a new claim nor another outcome is
// legal. Only partial reads need to detach claims from future settlements.
func (r *RoundResults) snapshot() (RoundResults, error) {
	if r.data != nil {
		return *r, nil
	}
	entries := r.entries()
	if len(entries) == 0 {
		return RoundResults{}, nil
	}
	wire := roundResultsWire{Model: r.model, Sequence: r.sequence, CallCount: r.CallCount(), Entries: entries}
	data, err := jsonv2.Marshal(wire, jsonv2.Deterministic(true))
	if err != nil {
		return RoundResults{}, err
	}
	if r.Complete() {
		r.data = data
		return *r, nil
	}
	partial := *r
	partial.claims = slices.Clone(r.claims)
	partial.data = data
	return partial, nil
}

// Declarations follow proposal order even when their settlements arrive out of order.
func (r *RoundResults) nextCall() (chat.ToolCall, bool) {
	if r == nil || len(r.claims) >= len(r.calls) {
		return chat.ToolCall{}, false
	}
	return r.calls[len(r.claims)], true
}

type ResultEntry struct {
	Reference     run.EffectID      `json:"reference"`
	ToolCallIndex uint32            `json:"tool_call_index"`
	Call          chat.ToolCall     `json:"call"`
	Result        chat.ToolResult   `json:"result"`
	Disposition   ResultDisposition `json:"disposition"`
}

type roundResultsWire struct {
	Model     run.EffectID  `json:"model"`
	Sequence  uint64        `json:"model_call_sequence"`
	CallCount uint32        `json:"call_count"`
	Entries   []ResultEntry `json:"entries"`
}
