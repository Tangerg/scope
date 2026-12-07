package interaction

import (
	"bytes"
	"cmp"
	"encoding/json"
	jsonv2 "encoding/json/v2"
	"fmt"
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
	model      run.EffectID
	sequence   uint64
	calls      []chat.ToolCall
	proposal   *chat.Message
	references []run.EffectID
	entries    []ResultEntry
	data       json.RawMessage
}

func (r RoundResults) ProcessID() run.ProcessID    { return r.model.Process }
func (r RoundResults) ModelEffectID() run.EffectID { return r.model }
func (r RoundResults) ModelCallSequence() uint64   { return r.sequence }
func (r RoundResults) CallCount() uint32           { return uint32(len(r.calls)) }

func (r RoundResults) Reference(index uint32) (run.EffectID, bool) {
	if uint64(index) >= uint64(len(r.references)) {
		return run.EffectID{}, false
	}
	return r.references[index], true
}

func (r RoundResults) Complete() bool        { return len(r.calls) > 0 && len(r.entries) == len(r.calls) }
func (r RoundResults) JSON() json.RawMessage { return bytes.Clone(r.data) }
func (r RoundResults) Digest() run.Digest    { return run.ComputeDigest(r.data) }

func (r RoundResults) Entries() []ResultEntry {
	entries := slices.Clone(r.entries)
	for index := range entries {
		entries[index].Result = entries[index].Result.Clone()
	}
	return entries
}

func (r *RoundResults) seal() error {
	slices.SortFunc(r.entries, func(left, right ResultEntry) int { return cmp.Compare(left.ToolCallIndex, right.ToolCallIndex) })
	data, err := jsonv2.Marshal(roundResultsWire{Model: r.model, Sequence: r.sequence, CallCount: uint32(len(r.calls)), Entries: r.entries}, jsonv2.Deterministic(true))
	if err != nil {
		return err
	}
	r.data = data
	return nil
}

func (r *RoundResults) result(definition *definition, index uint32, result toolCallResult, advertisementFailure string) error {
	if int(index) >= len(r.calls) {
		return ErrInvalidResult
	}
	call := r.calls[index]
	if err := definition.validateCallResult(call.Name, result, advertisementFailure); err != nil {
		return fmt.Errorf("%w: call %d: %w", ErrInvalidResult, index, err)
	}
	// A committed call settles once; a second result for it is a corrupt log.
	if slices.ContainsFunc(r.entries, func(entry ResultEntry) bool { return entry.ToolCallIndex == index }) {
		return ErrInvalidResult
	}
	r.entries = append(r.entries, ResultEntry{Reference: r.references[index], ToolCallIndex: index, Call: call, Result: result.toolResult(call), Disposition: result.Disposition})
	return nil
}

// Declarations follow proposal order even when their settlements arrive out of order.
func (r *RoundResults) nextCall() (chat.ToolCall, bool) {
	if r == nil || len(r.references) >= len(r.calls) {
		return chat.ToolCall{}, false
	}
	return r.calls[len(r.references)], true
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
