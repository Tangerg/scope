package interaction

import (
	"fmt"

	"github.com/Tangerg/scope/agent/run"
	"github.com/Tangerg/scope/core/chat"
	toolcontract "github.com/Tangerg/scope/core/tool"
)

// DelegateConfig exposes one exact child Program as a model-selectable
// Interaction capability. Name and Description are written for the model;
// lifecycle identity and resource authority remain frozen Framework values.
type DelegateConfig struct {
	// Name is the provider-compatible model Tool name.
	Name string

	Description string

	Child run.ChildBinding
}

// Delegate is an immutable, model-visible binding to one exact managed child
// Program. It is a composition value owned by Interaction, not an
// executable Tool or a second Process-start entry point.
type Delegate struct {
	definition toolcontract.Definition
	child      run.ChildBinding
}

// NewDelegate fixes the target at construction; model selection cannot change
// its Program, budget, or capabilities.
func NewDelegate(config DelegateConfig) (Delegate, error) {
	if !config.Child.Valid() || !run.ValidDescription(config.Description) {
		return Delegate{}, ErrInvalidDelegate
	}
	descriptor := config.Child.Program.Descriptor()
	if err := chat.ValidateToolName(config.Name); err != nil {
		return Delegate{}, fmt.Errorf("%w: %w", ErrInvalidDelegate, err)
	}
	definition := toolcontract.Definition{
		Name: config.Name, Description: config.Description,
		InputSchema: descriptor.InputSchema(),
	}
	if err := definition.Validate(); err != nil {
		return Delegate{}, fmt.Errorf("%w: model contract: %w", ErrInvalidDelegate, err)
	}
	return Delegate{
		definition: definition, child: config.Child,
	}, nil
}

// Valid reports whether d came from NewDelegate, which admits the complete
// model contract once.
func (d Delegate) Valid() bool { return d.child.Valid() }

func (d Delegate) validateResultOutput(output toolcontract.Output) error {
	payload, err := run.ParsePayload(output.Details)
	if err != nil {
		return fmt.Errorf("Delegate result output: %w", err)
	}
	_, err = d.child.Program.Descriptor().AdmitOutput(payload)
	return err
}

// delegateCallResult is the result a terminated delegated child gives its call.
func delegateCallResult(termination run.Termination) (toolCallResult, error) {
	if termination.Status() != run.StatusCompleted {
		diagnostic := "child ended with " + termination.Status().String() + " (" + termination.Cause().String() + ")"
		if termination.Reason() != "" {
			diagnostic += ": " + termination.Reason()
		}
		return failedCallResult(delegateDiagnostic(diagnostic)), nil
	}
	// A validated Completed termination always carries Output.
	output, _ := termination.Output()
	toolOutput, err := toolcontract.NewJSONOutput(output.JSON())
	if err != nil {
		return toolCallResult{}, fmt.Errorf("%w: encode Delegate Tool output: %w", ErrInvalidExecutionState, err)
	}
	return succeededCallResult(toolOutput), nil
}

func delegateDiagnostic(diagnostic string) toolcontract.Output {
	return toolcontract.NewTextOutput("delegated worker " + run.NormalizeDiagnostic(diagnostic))
}

// rejectedDelegateStartResult is shared by live execution and SettledResults so
// both report the same model-visible refusal.
func rejectedDelegateStartResult(failure run.Failure) toolCallResult {
	result := failedCallResult(delegateDiagnostic("child start failed: " + failure.String()))
	result.Disposition = ResultRejected
	return result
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
