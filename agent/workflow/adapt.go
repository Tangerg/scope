package workflow

import (
	"errors"
	"time"

	"github.com/Tangerg/scope/agent/run"
)

const (
	adaptInputStage  = "input"
	adaptChildStage  = "child"
	adaptOutputStage = "output"
)

// AdaptConfig describes the adapted Program. Revision and Configuration
// identify the two mappings, as in [Config].
type AdaptConfig struct {
	Name          string
	Description   string
	Revision      string
	Configuration any

	// Timeout, Budget, and Capabilities are those of the child's
	// [run.ChildBinding].
	Timeout      time.Duration
	Budget       run.Budget
	Capabilities run.CapabilitySet
}

// Adapt gives child another input and output. The new Program maps its input
// with input, runs child, and maps the result with output.
func Adapt[I, A, B, O any](
	build run.Build,
	config AdaptConfig,
	child run.Program[A, B],
	input TransformFunc[I, A],
	output TransformFunc[B, O],
) (run.Program[I, O], error) {
	inputStage, inputErr := Transform(adaptInputStage, input)
	childStage, childErr := Call(adaptChildStage, run.ChildBinding{Program: child.Erase(), Timeout: config.Timeout, Budget: config.Budget, Capabilities: config.Capabilities})
	outputStage, outputErr := Transform(adaptOutputStage, output)
	if err := errors.Join(inputErr, childErr, outputErr); err != nil {
		return run.Program[I, O]{}, err
	}
	return Compile[I, O](build, Config{
		Name: config.Name, Description: config.Description,
		Stages:   []Stage{inputStage, childStage, outputStage},
		Revision: config.Revision, Configuration: config.Configuration,
	})
}
