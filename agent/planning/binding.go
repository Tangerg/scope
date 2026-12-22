package planning

import (
	"github.com/Tangerg/scope/agent/run"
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
