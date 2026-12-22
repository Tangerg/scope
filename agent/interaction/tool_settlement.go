package interaction

import (
	"fmt"
	"slices"

	"github.com/Tangerg/scope/agent/internal/enum"
	"github.com/Tangerg/scope/agent/run"
	"github.com/Tangerg/scope/core/chat"
	"github.com/Tangerg/scope/core/metering"
	"github.com/Tangerg/scope/core/tool"
)

// ToolOutcome classifies one committed tool call. Every projection of a tool
// settlement reads it rather than re-deriving it from the settlement's parts.
// The outcomes of a result the model received are its ResultDisposition.
type ToolOutcome string

const (
	ToolOutcomeInvalid       ToolOutcome = ""
	ToolOutcomeSucceeded                 = ToolOutcome(ResultSucceeded)
	ToolOutcomeFailed                    = ToolOutcome(ResultFailed)
	ToolOutcomeRejected                  = ToolOutcome(ResultRejected)
	ToolOutcomeInputRequired ToolOutcome = "input_required"
	// ToolOutcomeDispatchFailed means dispatch failed definitely; no result
	// reached the model.
	ToolOutcomeDispatchFailed ToolOutcome = "dispatch_failed"
	ToolOutcomeUnknown        ToolOutcome = "unknown"
)

func (t ToolOutcome) Valid() bool {
	switch t {
	case ToolOutcomeSucceeded, ToolOutcomeFailed, ToolOutcomeRejected, ToolOutcomeInputRequired, ToolOutcomeDispatchFailed, ToolOutcomeUnknown:
		return true
	default:
		return false
	}
}

func (t ToolOutcome) String() string { return enum.String(t) }

// DecodeToolSettlement projects the committed outcome for call.
func DecodeToolSettlement(call chat.ToolCall, outcome run.Settlement) (ToolSettlement, error) {
	if err := call.Validate(); err != nil {
		return ToolSettlement{}, fmt.Errorf("%w: tool call: %w", ErrInvalidProtocol, err)
	}
	executed, err := operationToolCall.read(outcome)
	if err != nil {
		return ToolSettlement{}, err
	}
	settlement := ToolSettlement{Outcome: executed.toolOutcome(), Diagnostic: executed.diagnostic, Evidence: executed.Evidence, Receipts: executed.Receipts}
	if result := executed.result.ToolResult; result != nil && result.Completion != nil {
		settlement.Result = new(result.Completion.toolResult(call))
	}
	return settlement, nil
}

// ToolSettlement is a detached projection of a committed tool Effect.
type ToolSettlement struct {
	Outcome    ToolOutcome        `json:"outcome"`
	Result     *chat.ToolResult   `json:"result,omitzero"`
	Diagnostic string             `json:"diagnostic,omitzero"`
	Evidence   *tool.Output       `json:"evidence,omitzero"`
	Receipts   []metering.Receipt `json:"usage_receipts,omitzero"`
}

func (t ToolSettlement) Clone() ToolSettlement {
	if t.Result != nil {
		t.Result = new(t.Result.Clone())
	}
	if t.Evidence != nil {
		t.Evidence = new(t.Evidence.Clone())
	}
	t.Receipts = slices.Clone(t.Receipts)
	return t
}
