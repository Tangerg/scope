package workflow

import (
	"fmt"
	"math"

	"github.com/Tangerg/scope/agent/run"
)

type FirstConfig struct {
	// ID is unique within the Workflow and remains stable across restoration.
	ID string

	// Branches is a non-empty list in stable declaration order. Every branch
	// accepts one input schema and produces one output schema.
	Branches []Branch

	// MaxConcurrency is the positive number of branches that may run at once. The
	// next one starts as soon as a running one ends without an output, so a
	// MaxConcurrency of one makes each branch the fallback of the one before it.
	MaxConcurrency uint32
}

// First constructs the Stage that runs its Branches on the current value until
// one completes, and outputs what that one returned. The branches still running
// are canceled, and the Stage waits for them to end. When no branch completes,
// the Workflow fails as any other Stage would.
func First(config FirstConfig) (Stage, error) {
	if !run.QualifiedName(config.ID).Valid() || len(config.Branches) == 0 || uint64(len(config.Branches)) > math.MaxUint32 ||
		!config.Branches[0].Child.Valid() || config.MaxConcurrency == 0 || uint64(config.MaxConcurrency) > uint64(len(config.Branches)) {
		return Stage{}, fmt.Errorf("%w: first %q requires a qualified ID, bound Branches, and MaxConcurrency between one and its Branches", ErrInvalidStage, config.ID)
	}
	descriptor := config.Branches[0].Child.Program.Descriptor()
	input, output := descriptor.InputSchema(), descriptor.OutputSchema()
	branches, err := admitBranches(config.Branches, input, output)
	if err != nil {
		return Stage{}, fmt.Errorf("%w: first %q: %w", ErrInvalidStage, config.ID, err)
	}
	maxConcurrency := int(config.MaxConcurrency)
	return Stage{
		shape:        StageTopology{ID: config.ID, Kind: StageKindFirst, InputSchema: input, OutputSchema: output, MaxConcurrency: config.MaxConcurrency},
		children:     branches,
		retainsInput: maxConcurrency < len(branches),
		open: func(_ cursor, encoded run.Payload) (batch, error) {
			return batch{members: branchMembers(branches, encoded), maxConcurrency: maxConcurrency, need: needFirstOutput, finish: onOutput(forward)}, nil
		},
	}, nil
}
