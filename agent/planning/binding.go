package planning

import (
	"errors"
	"fmt"

	"github.com/Tangerg/scope/agent/run"
	"github.com/Tangerg/scope/jsonschema"
)

// ChildInputFunc derives an Action's input from the planning input and the
// WorldState observed when the Action is selected. It must be deterministic.
type ChildInputFunc func(processInput run.Payload, worldState WorldState) (run.Payload, error)

// ActionBinding pairs one Action's prediction with the Program that performs
// it. A child that completes has performed the Action, whatever its output:
// only the next observation establishes the effects. A child that ends any
// other way is a failed attempt.
type ActionBinding struct {
	Action Action
	Child  run.ChildBinding
	// Input is nil when the child accepts the planning input itself.
	Input ChildInputFunc
}

func (a ActionBinding) validate(input jsonschema.Schema) error {
	if !a.Action.Valid() || !a.Child.Valid() {
		return errors.New("an Action and a Child are required")
	}
	if a.Input == nil && !input.Equal(a.Child.Program.Descriptor().InputSchema()) {
		return fmt.Errorf("the child of Action %q does not declare the planning input it is passed", a.Action.name)
	}
	return nil
}
