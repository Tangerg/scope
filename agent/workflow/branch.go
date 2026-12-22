package workflow

import (
	"fmt"
	"slices"

	"github.com/Tangerg/scope/agent/run"
	"github.com/Tangerg/scope/jsonschema"
)

// Branch names one child among the several a Switch selects from or a Fork
// runs.
type Branch struct {
	// ID is unique within the Stage and remains stable across restoration.
	ID    string
	Child run.ChildBinding
}

func (b Branch) topology() BindingTopology {
	descriptor := b.Child.Program.Descriptor()
	return BindingTopology{
		ID: b.ID, ProgramRef: b.Child.Program.ProgramRef(),
		InputSchema: descriptor.InputSchema(), OutputSchema: descriptor.OutputSchema(),
		Budget: b.Child.Budget, Capabilities: b.Child.Capabilities,
	}
}

// admitBranches detaches declared once every Branch is uniquely named and has
// exactly the given contract.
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
