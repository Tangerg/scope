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

// ToolOutcome is the outcome of a tool Effect. If the call has a result for the
// model, it equals the ResultDisposition.
type ToolOutcome string

const (
	ToolOutcomeInvalid       ToolOutcome = ""
	ToolOutcomeSucceeded                 = ToolOutcome(ResultSucceeded)
	ToolOutcomeFailed                    = ToolOutcome(ResultFailed)
	ToolOutcomeRejected                  = ToolOutcome(ResultRejected)
	ToolOutcomeInputRequired ToolOutcome = "input_required"
	// ToolOutcomeDispatchFailed means that the call failed definitely and has
	// no result for the model.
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

// DecodeToolSettlement decodes the outcome of the tool Effect that runs call.
func DecodeToolSettlement(call chat.ToolCall, outcome run.Settlement) (ToolSettlement, error) {
	if err := call.Validate(); err != nil {
		return ToolSettlement{}, fmt.Errorf("%w: tool call: %w", ErrInvalidProtocol, err)
	}
	executed, err := operationToolCall.read(outcome)
	if err != nil {
		return ToolSettlement{}, err
	}
	return executed.toolSettlement(call), nil
}

// ToolSettlement is the outcome of a tool Effect. Evidence is the output
// observed of a call whose outcome is unknown.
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
