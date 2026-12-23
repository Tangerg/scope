package planning

import (
	"errors"
	"fmt"

	"github.com/Tangerg/scope/agent/run"
	"github.com/Tangerg/scope/jsonschema"
)

// ChildInputFunc derives the input of a child from the planning input and the
// WorldState the action was planned in. It keeps the rules for Step callbacks
// of [github.com/Tangerg/scope/agent].
type ChildInputFunc func(processInput run.Payload, worldState WorldState) (run.Payload, error)

// ActionBinding names the Program that performs an Action. A child that
// completes has performed it, whatever its output; one that ends in any other
// way is a failed attempt.
type ActionBinding struct {
	Action Action
	Child  run.ChildBinding
	// Input may be nil if Child takes the planning input itself.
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
