package workflow

import (
	"fmt"
	"slices"

	"github.com/Tangerg/scope/agent/run"
	"github.com/Tangerg/scope/jsonschema"
)

// SwitchSelector returns the ID of the Branch to run. It keeps the rules for
// Step callbacks of [github.com/Tangerg/scope/agent].
type SwitchSelector[I any] func(input I) (branchID string, err error)

type SwitchConfig[I any] struct {
	ID string

	Select SwitchSelector[I]

	// Branches take an I and have the same output schema. At least one is
	// required.
	Branches []Branch
}

// Switch returns the Stage that runs the Branch its selector names on the
// current value.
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
			if index < 0 {
				return batch{}, fmt.Errorf("%w: %q", ErrUnknownBranch, at.Branch)
			}
			return lone(member{id: at.Branch, child: &branches[index].Child, input: encoded}, forward), nil
		},
	}, nil
}
