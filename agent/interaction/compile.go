package interaction

import (
	"fmt"

	"github.com/Tangerg/scope/agent/run"
)

type Config struct {
	Name        string
	Description string
	Model       ModelSource
	// MaxModelCalls bounds the model calls of one Interaction. The zero value
	// is unlimited, and a limit of zero is an error.
	MaxModelCalls run.Quota
	// MaxResponseBytes bounds the encoded result of each model call and context
	// preparation. Zero selects run.MaxPayloadBytes, and a limit that cannot
	// hold the smallest response is an error.
	MaxResponseBytes int
	// Tools are the Tools and Delegates the model may call.
	Tools ToolSet
	// A nil ContextPolicy leaves the context unchanged.
	ContextPolicy   ContextPolicy
	ContextPreparer ContextPreparer
	// PreparationTrigger requires a ContextPreparer. Nil selects every call.
	PreparationTrigger PreparationTrigger
	// Output sets a typed output format. It requires a finite MaxModelCalls,
	// and Input and PreparedContext.Request must then leave
	// Options.OutputFormat unset.
	Output OutputContract
	// CompletionValidator runs only on a completion that Output accepts.
	CompletionValidator CompletionValidator
	// Revision names the Step callbacks: the decoder of Output, ContextPolicy,
	// PreparationTrigger, and CompletionValidator. It is required exactly when
	// one of them is set. Tools has a Revision of its own.
	Revision string
}

// ValidateProgram returns run.ErrInvalidProgram unless program came from
// [Compile]. Other Programs can have the same input and output types.
func ValidateProgram(program run.Program[Input, Output]) error {
	_, err := definitionOf(program)
	return err
}

// Compile returns the Program that runs the model and tool loop of config.
func Compile(build run.Build, config Config) (run.Program[Input, Output], error) {
	var zero run.Program[Input, Output]
	callbacks := config.Output.format != nil || config.ContextPolicy != nil || config.PreparationTrigger != nil || config.CompletionValidator != nil
	if callbacks != (config.Revision != "") {
		return zero, fmt.Errorf("%w: Revision must identify the configured Step-side callbacks", run.ErrInvalidProgram)
	}
	definition, err := newDefinition(config)
	if err != nil {
		return zero, err
	}
	dispatcher, err := newDispatcher(definition, config)
	if err != nil {
		return zero, err
	}
	return build.Bind[Input, Output](run.BindingConfig{
		Definition: definition, Children: definition.tools.childPrograms(), Dispatcher: dispatcher,
		Revision: config.Revision, Configuration: dispatcher.configuration(),
	})
}
