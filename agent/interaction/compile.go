package interaction

import (
	"fmt"

	"github.com/Tangerg/scope/agent/run"
)

// Config describes one Interaction. Cumulative quotas default to unlimited;
// the Host retains cancellation and capacity controls.
type Config struct {
	Name        string
	Description string
	Model       ModelSource
	// MaxModelCalls bounds model Effects in one Interaction. Its zero value is
	// unlimited; a finite zero is rejected because an Interaction needs a model call.
	MaxModelCalls run.Quota
	// MaxResponseBytes bounds each prepared-context and model-result
	// settlement. Zero uses the runtime payload limit; a limit below the
	// smallest complete model response is rejected.
	MaxResponseBytes int
	// Tools freezes tool admission and execution policy.
	Tools ToolSet
	// Delegates is the frozen model-visible manifest of exact child Programs.
	// Names must be unique and must not collide with ordinary Tools.
	Delegates []Delegate
	// ContextPolicy optionally rewrites the retained context before each model
	// call. Nil keeps WorkingContext unchanged.
	ContextPolicy ContextPolicy
	// ContextPreparer, when set, prepares the model context as an external
	// Effect before each model call PreparationTrigger selects.
	ContextPreparer ContextPreparer
	// PreparationTrigger requires a ContextPreparer. Nil selects every call.
	PreparationTrigger PreparationTrigger
	// Output optionally fixes a typed format. It requires a finite MaxModelCalls
	// and a Revision covering the decoder. Input and PreparedContext.Request
	// must then leave Options.OutputFormat unset.
	Output OutputContract
	// CompletionValidator optionally verifies a proposed final semantic output
	// against the current WorkingContext and accumulated typed Delegate
	// Artifacts. It runs only after Output accepts the completion. Without one,
	// no Delegate Artifact is retained beyond the round that produced it.
	CompletionValidator CompletionValidator
	// Revision identifies the Step-side callbacks the Interaction runs and
	// replays: the Output decoder, ContextPolicy, PreparationTrigger and
	// CompletionValidator. It is required exactly when one of them is set.
	// Declarative configuration is digested automatically, the ToolSet carries
	// its own Revision, and Effect-side collaborators, such as the model, the
	// ContextPreparer, Tool execution and middleware, do not affect replay.
	Revision string
}

// ValidateProgram returns run.ErrInvalidProgram unless Compile bound program.
// Another strategy can share Input and Output without recording a conversation.
func ValidateProgram(program run.Program[Input, Output]) error {
	_, err := definitionOf(program)
	return err
}

// Compile freezes the real model loop, binds its child programs and checks its
// Go input/output against the same schemas used at dispatch and recovery.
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
		Definition: definition, Children: definition.boundPrograms(), Dispatcher: dispatcher,
		Revision: config.Revision, Configuration: dispatcher.configuration(),
	})
}
