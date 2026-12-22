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
	Disposition ResultDisposition         `json:"disposition"`
	Output      tool.Output               `json:"output"`
	Discovery   *chat.ToolDiscoveryResult `json:"discovery,omitzero"`
}

func (*toolCallResult) callProgress() {}

func succeededCallResult(output tool.Output) toolCallResult {
	return toolCallResult{Disposition: ResultSucceeded, Output: output}
}

func failedCallResult(output tool.Output) toolCallResult {
	return toolCallResult{Disposition: ResultFailed, Output: output}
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

// toolDispatchResult is the result of one tool call Effect: the answer to the
// call, or the input the Tool asks for before it can answer.
type toolDispatchResult struct {
	Completion   *toolCallResult    `json:"completion,omitzero"`
	InputRequest *tool.InputRequest `json:"input_request,omitzero"`
	// The external call completed before this local projection failed. Keeping
	// both facts lets Step fail without inventing external uncertainty.
	AdvertisementFailure string `json:"advertisement_failure,omitzero"`
}

func (t toolDispatchResult) settlement() (run.Settlement, error) {
	return resultEnvelope{ToolResult: &t}.settlement()
}

func (t toolDispatchResult) validate() error {
	if (t.Completion == nil) == (t.InputRequest == nil) {
		return fmt.Errorf("%w: Tool dispatch requires one result or input request", ErrInvalidProtocol)
	}
	if t.AdvertisementFailure != "" && (!run.ValidDiagnostic(t.AdvertisementFailure) ||
		t.Completion == nil || t.Completion.Disposition != ResultSucceeded || t.Completion.Discovery != nil) {
		return fmt.Errorf("%w: advertisement failure requires a completed Tool and no declaration", ErrInvalidProtocol)
	}
	if t.InputRequest != nil {
		if !t.InputRequest.Valid() {
			return fmt.Errorf("%w: tool input: %w", ErrInvalidProtocol, tool.ErrInvalidInputRequest)
		}
		return nil
	}
	return t.Completion.validate()
}
