package workflow

import (
	"fmt"
	"math"

	"github.com/Tangerg/scope/agent/run"
)

type FirstConfig struct {
	ID string

	// Branches have the same input and output schemas. At least one is
	// required.
	Branches []Branch

	// MaxConcurrency bounds the branches that run at once and must be positive.
	// With one, each branch is the fallback of the one before it.
	MaxConcurrency uint32
}

// First returns the Stage that runs Branches on the current value until one
// completes, and outputs what that one returned. It cancels the others and
// waits for them to end. If none completes, the Workflow fails.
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
