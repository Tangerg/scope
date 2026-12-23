package workflow

import (
	"fmt"
	"slices"

	"github.com/Tangerg/scope/agent/run"
	"github.com/Tangerg/scope/jsonschema"
)

// Branch names one child among the several a Switch selects from and a First or
// Fork runs.
type Branch struct {
	// ID is unique within the Stage and remains stable across restoration.
	ID    string
	Child run.ChildBinding
}

func (b Branch) topology() BindingTopology {
	descriptor := b.Child.Program.Descriptor()
	return BindingTopology{
		ID: b.ID, Program: b.Child.Program.Ref(),
		InputSchema: descriptor.InputSchema(), OutputSchema: descriptor.OutputSchema(),
		TimeoutNS: b.Child.Timeout.Nanoseconds(), Budget: b.Child.Budget, Capabilities: b.Child.Capabilities,
	}
}

func branchMembers(branches []Branch, input run.Payload) []member {
	members := make([]member, len(branches))
	for index := range branches {
		members[index] = member{id: branches[index].ID, child: &branches[index].Child, input: input}
	}
	return members
}

func admitBranches(declared []Branch, input, output jsonschema.Schema) ([]Branch, error) {
	names := make(map[string]struct{}, len(declared))
	for index, branch := range declared {
		if !run.QualifiedName(branch.ID).Valid() || !branch.Child.Valid() {
			return nil, fmt.Errorf("branch at index %d", index)
		}
		if _, duplicate := names[branch.ID]; duplicate {
			return nil, fmt.Errorf("duplicate branch %q", branch.ID)
		}
		names[branch.ID] = struct{}{}
		if !accepts(branch.Child, input, output) {
			return nil, fmt.Errorf("branch %q schema mismatch", branch.ID)
		}
	}
	return slices.Clone(declared), nil
}

func accepts(child run.ChildBinding, input, output jsonschema.Schema) bool {
	descriptor := child.Program.Descriptor()
	return input.Equal(descriptor.InputSchema()) && output.Equal(descriptor.OutputSchema())
}
