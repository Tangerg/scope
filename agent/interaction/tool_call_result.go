package interaction

import (
	"fmt"
	"maps"
	"slices"
	"strconv"
	"strings"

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
	Disposition ResultDisposition         `json:"disposition"`
	Output      tool.Output               `json:"output"`
	Discovery   *chat.ToolDiscoveryResult `json:"discovery,omitzero"`
}

func succeededCallResult(output tool.Output) toolCallResult {
	return toolCallResult{Disposition: ResultSucceeded, Output: output}
}

func failedCallResult(output tool.Output) toolCallResult {
	return toolCallResult{Disposition: ResultFailed, Output: output}
}

// unavailable and invalidArguments are the model-visible reasons a call is
// refused before its Tool runs; batch admission and dispatch both give them.
// A deferred Tool names what loads it, so the model can recover in one step.
func (t toolManifest) unavailable(name string) string {
	entry, found := t.entries[name]
	if !found || !entry.deferred() {
		return fmt.Sprintf("tool %q does not exist", name)
	}
	var loaders []string
	for _, candidate := range slices.Sorted(maps.Keys(t.entries)) {
		if entry := t.entries[candidate]; entry.project != nil && !entry.deferred() {
			loaders = append(loaders, strconv.Quote(candidate))
		}
	}
	if len(loaders) == 0 {
		return fmt.Sprintf("tool %q is not loaded; search for it first", name)
	}
	return fmt.Sprintf("tool %q is not loaded; call %s first", name, strings.Join(loaders, " or "))
}

func invalidArguments(name, diagnostic string) string {
	return fmt.Sprintf("invalid arguments for %q: %s", name, run.NormalizeDiagnostic(diagnostic))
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
	return chat.ToolResult{ID: call.ID, Name: call.Name, Output: t.Output, IsError: t.Disposition != ResultSucceeded, Discovery: t.Discovery}
}

func (t toolCallResult) validate() error {
	if !t.Disposition.Valid() {
		return fmt.Errorf("%w: tool_result disposition is invalid", ErrInvalidProtocol)
	}
	if err := t.Output.Validate(); err != nil {
		return fmt.Errorf("%w: tool_result: %w", ErrInvalidProtocol, err)
	}
	if t.Discovery != nil {
		if t.Disposition != ResultSucceeded {
			return fmt.Errorf("%w: failed tool_result cannot disclose Tools", ErrInvalidProtocol)
		}
		if err := t.Discovery.Validate(); err != nil {
			return fmt.Errorf("%w: tool_result discovery: %w", ErrInvalidProtocol, err)
		}
	}
	return nil
}
