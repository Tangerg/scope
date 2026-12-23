package workflow

import (
	"fmt"
	"slices"

	"github.com/Tangerg/scope/agent/run"
	"github.com/Tangerg/scope/jsonschema"
)

// SwitchSelector returns the ID of the Branch to run for the current value.
// Like TransformFunc it runs inside the replayed Step, so it must be bounded,
// deterministic and side-effect-free, and it takes no context.
type SwitchSelector[I any] func(input I) (branchID string, err error)

type SwitchConfig[I any] struct {
	// ID is unique within the Workflow and remains stable across restoration.
	ID string

	Select SwitchSelector[I]

	// Branches is a non-empty list in stable declaration order.
	Branches []Branch
}

// Switch constructs the Stage that runs the one Branch its selector names.
// Every Branch must accept I and produce one exactly matching output schema.
func Switch[I any](config SwitchConfig[I]) (Stage, error) {
	if !run.QualifiedName(config.ID).Valid() || config.Select == nil || len(config.Branches) == 0 || !config.Branches[0].Child.Valid() {
		return Stage{}, fmt.Errorf("%w: switch %q requires a qualified ID, a Select function and bound Branches", ErrInvalidStage, config.ID)
	}
	input, err := jsonschema.For[I]()
	if err != nil {
		return Stage{}, fmt.Errorf("%w: switch %q schema: %w", ErrInvalidStage, config.ID, err)
	}
	output := config.Branches[0].Child.Program.Descriptor().OutputSchema()
	branches, err := admitBranches(config.Branches, input, output)
	if err != nil {
		return Stage{}, fmt.Errorf("%w: switch %q: %w", ErrInvalidStage, config.ID, err)
	}
	selector := config.Select
	return Stage{
		shape:        StageTopology{ID: config.ID, Kind: StageKindSwitch, InputSchema: input, OutputSchema: output},
		children:     branches,
		runsHostCode: true,
		begin: func(encoded run.Payload) (cursor, error) {
			value, err := encoded.Decode[I]()
			if err != nil {
				return cursor{}, err
			}
			selected, err := selector(value)
			if err != nil {
				return cursor{}, fmt.Errorf("selector: %w", err)
			}
			return cursor{Branch: selected}, nil
		},
		open: func(at cursor, encoded run.Payload) (batch, error) {
			index := slices.IndexFunc(branches, func(branch Branch) bool { return branch.ID == at.Branch })
			if index < 0 || at.Iteration != 0 {
				return batch{}, fmt.Errorf("%w: %q", ErrUnknownBranch, at.Branch)
			}
			return lone(member{id: at.Branch, child: &branches[index].Child, input: encoded}, forward), nil
		},
	}, nil
}
