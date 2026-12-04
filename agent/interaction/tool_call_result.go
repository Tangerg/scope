package interaction

import (
	"fmt"

	"github.com/Tangerg/scope/agent/run"
	"github.com/Tangerg/scope/core/chat"
	"github.com/Tangerg/scope/core/tool"
)

// toolCallResult is what executing one ToolCall adds: its output, disposition,
// and advertisements. The call owns the ID and name that the model-facing
// chat.ToolResult carries, and the frozen ToolSet owns whether a successful
// result completes directly, so neither is stored here. Disposition is decided
// once, where the outcome is classified; every rendering reads it.
type toolCallResult struct {
	Disposition         ResultDisposition `json:"disposition"`
	Output              tool.Output       `json:"output"`
	AdvertisedToolNames []string          `json:"advertised_tool_names,omitempty"`
}

func succeededCallResult(output tool.Output) toolCallResult {
	return toolCallResult{Disposition: ResultSucceeded, Output: output}
}

func failedCallResult(output tool.Output) toolCallResult {
	return toolCallResult{Disposition: ResultFailed, Output: output}
}

// unavailableTool and invalidArguments are the model-visible reasons a call is
// refused before its Tool runs; batch admission and dispatch both give them.
func unavailableTool(name string) string { return fmt.Sprintf("tool %q is not available", name) }

func invalidArguments(name, diagnostic string) string {
	return fmt.Sprintf("%q has invalid arguments: %s", name, run.NormalizeDiagnostic(diagnostic))
}

// rejectedCallResult refuses a call before its Tool runs; diagnostic is the
// complete model-visible explanation.
func rejectedCallResult(diagnostic string) toolCallResult {
	return toolCallResult{Disposition: ResultRejected, Output: tool.NewTextOutput(diagnostic)}
}

// settleToolCall projects only definite outcomes into model context. Unclassified
// errors and invalid output retain uncertainty at the Effect boundary.
func settleToolCall(outcome tool.Result, cause error) (toolDispatchResult, error) {
	if cause == nil {
		if err := outcome.Validate(); err != nil {
			return toolDispatchResult{}, fmt.Errorf("tool returned invalid output: %w", err)
		}
		return definiteToolResult(outcome, ResultSucceeded)
	}
	failure, definite := tool.ClassifyFailure(cause)
	if !definite {
		return toolDispatchResult{}, cause
	}
	disposition := ResultFailed
	if failure.Kind() == tool.FailureKindRejected {
		disposition = ResultRejected
	}
	return definiteToolResult(tool.Result{Output: failure.Output()}, disposition)
}

// The bound Tool or investigator admitted the output contract. Freeze the
// receipt before an advertising callback can touch the original result.
func definiteToolResult(result tool.Result, disposition ResultDisposition) (toolDispatchResult, error) {
	if !disposition.Valid() {
		return toolDispatchResult{}, fmt.Errorf("%w: invalid Tool disposition", ErrInvalidProtocol)
	}
	if result.InputRequest != nil {
		if disposition != ResultSucceeded {
			return toolDispatchResult{}, fmt.Errorf("%w: unsuccessful Tool requested input", ErrInvalidProtocol)
		}
		return toolDispatchResult{InputRequest: new(*result.InputRequest)}, nil
	}
	return toolDispatchResult{Completion: &toolCallResult{Disposition: disposition, Output: result.Output.Clone()}}, nil
}

// toolResult renders the result the model sees for call.
func (t toolCallResult) toolResult(call chat.ToolCall) chat.ToolResult {
	return chat.ToolResult{ID: call.ID, Name: call.Name, Output: t.Output, IsError: t.Disposition != ResultSucceeded}
}

func (t toolCallResult) validate() error {
	if !t.Disposition.Valid() {
		return fmt.Errorf("%w: tool_result disposition is invalid", ErrInvalidProtocol)
	}
	if err := t.Output.Validate(); err != nil {
		return fmt.Errorf("%w: tool_result: %w", ErrInvalidProtocol, err)
	}
	if t.Disposition != ResultSucceeded && len(t.AdvertisedToolNames) != 0 {
		return fmt.Errorf("%w: failed tool_result cannot advertise Tools", ErrInvalidProtocol)
	}
	if err := validateAdvertisedToolNames(t.AdvertisedToolNames); err != nil {
		return fmt.Errorf("%w: tool_result advertised Tools: %w", ErrInvalidProtocol, err)
	}
	return nil
}

func (t toolCallResult) validateCall(call chat.ToolCall) error {
	if err := t.validate(); err != nil {
		return err
	}
	if err := t.toolResult(call).Validate(); err != nil {
		return fmt.Errorf("%w: tool_result: %w", ErrInvalidProtocol, err)
	}
	return nil
}
