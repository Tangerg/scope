package interaction

import (
	"fmt"
	"strconv"

	"github.com/Tangerg/scope/agent/internal/strategy/child"
	"github.com/Tangerg/scope/agent/run"
	"github.com/Tangerg/scope/core/chat"
	"github.com/Tangerg/scope/core/tool"
)

type DelegateConfig struct {
	// Name is the tool name the model calls; see [chat.ValidateToolName].
	Name string

	Description string

	Child run.ChildBinding
}

// Delegate offers the model a child Program as a tool. A call starts the child,
// and the child's output is the tool result.
type Delegate struct {
	definition tool.Definition
	child      run.ChildBinding
}

func NewDelegate(config DelegateConfig) (Delegate, error) {
	if !config.Child.Valid() {
		return Delegate{}, fmt.Errorf("%w: Child is unbound", ErrInvalidDelegate)
	}
	if !run.ValidDescription(config.Description) {
		return Delegate{}, fmt.Errorf("%w: Description must be non-empty, trimmed UTF-8 within %d bytes", ErrInvalidDelegate, run.MaxDescriptionBytes)
	}
	if err := chat.ValidateToolName(config.Name); err != nil {
		return Delegate{}, fmt.Errorf("%w: %w", ErrInvalidDelegate, err)
	}
	definition := tool.Definition{
		Name: config.Name, Description: config.Description,
		InputSchema: config.Child.Program.Descriptor().InputSchema(),
	}
	if err := definition.Validate(); err != nil {
		return Delegate{}, fmt.Errorf("%w: model contract: %w", ErrInvalidDelegate, err)
	}
	return Delegate{definition: definition, child: config.Child}, nil
}

func (d Delegate) Valid() bool { return d.child.Valid() }

func (d Delegate) validateResultOutput(output tool.Output) error {
	payload, err := run.ParsePayload(output.Details)
	if err != nil {
		return fmt.Errorf("delegate result output: %w", err)
	}
	_, err = d.child.Program.Descriptor().AdmitOutput(payload)
	return err
}

func delegateResult(delegated child.Invocation) (toolCallResult, error) {
	if refusal := delegated.Rejection(); refusal.Valid() {
		return rejectedCallResult(delegateDiagnostic("child start failed: " + refusal.String())), nil
	}
	termination := delegated.Termination()
	output, completed := termination.Output()
	if !completed {
		return failedCallResult(tool.NewTextOutput(delegateDiagnostic(child.Diagnostic("child", termination)))), nil
	}
	result, err := tool.NewJSONOutput(output.JSON())
	if err != nil {
		return toolCallResult{}, fmt.Errorf("%w: encode Delegate Tool output: %w", ErrInvalidProtocol, err)
	}
	return succeededCallResult(result), nil
}

func delegateDiagnostic(diagnostic string) string {
	return "delegated worker " + run.NormalizeDiagnostic(diagnostic)
}

func (d Delegate) childSpec(sequence uint64, call chat.ToolCall) (run.ChildSpec, error) {
	input, err := run.ParsePayload([]byte(call.Request().Input()))
	if err != nil {
		return run.ChildSpec{}, fmt.Errorf("arguments are not valid JSON: %w", err)
	}
	key, err := DelegateChildKey(sequence, call)
	if err != nil {
		return run.ChildSpec{}, err
	}
	spec, err := d.child.Spec(key, input)
	if err != nil {
		return run.ChildSpec{}, fmt.Errorf("arguments violate the delegated worker input contract: %w", err)
	}
	return spec, nil
}

const delegateChildKeyNamespace = "interaction.delegate"

// DelegateChildKey returns the key of the child that toolCall starts when the
// model makes it in the model call with that sequence.
func DelegateChildKey(modelCallSequence uint64, toolCall chat.ToolCall) (run.ChildKey, error) {
	if modelCallSequence == 0 {
		return run.ChildKey{}, fmt.Errorf("%w: model call sequence is zero", ErrInvalidProtocol)
	}
	if err := toolCall.Validate(); err != nil {
		return run.ChildKey{}, fmt.Errorf("%w: tool call: %w", ErrInvalidProtocol, err)
	}
	return run.DeriveChildKey(delegateChildKeyNamespace, strconv.FormatUint(modelCallSequence, 10), toolCall.ID, toolCall.Name)
}
