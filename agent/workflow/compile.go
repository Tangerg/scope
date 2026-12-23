package workflow

import (
	"fmt"
	"slices"

	"github.com/Tangerg/scope/agent/run"
)

// Config declares a Workflow. The output schema of a Stage equals the input
// schema of the next one. Revision names the callbacks of the Stages, and
// Configuration holds the settings they capture.
type Config struct {
	Name          string
	Description   string
	Stages        []Stage
	Revision      string
	Configuration any
}

func Compile[I, O any](build run.Build, config Config) (run.Program[I, O], error) {
	var zero run.Program[I, O]

	definition, err := newDefinition(config)
	if err != nil {
		return zero, err
	}
	runsHostCode := slices.ContainsFunc(definition.stages, func(stage Stage) bool { return stage.runsHostCode })
	if runsHostCode != (config.Revision != "") || !runsHostCode && config.Configuration != nil {
		return zero, fmt.Errorf("%w: Revision must identify the configured stage callbacks", run.ErrInvalidProgram)
	}
	configuration := struct {
		Graph     Topology `json:"graph"`
		Callbacks any      `json:"callbacks,omitzero"`
	}{Graph: definition.Topology(), Callbacks: config.Configuration}
	return build.Bind[I, O](run.BindingConfig{
		Definition: definition, Children: definition.boundPrograms(), Revision: config.Revision,
		Configuration: configuration,
	})
}
