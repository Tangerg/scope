package workflow

import (
	"context"
	"errors"
	"fmt"
	"math"

	"github.com/Tangerg/scope/agent/run"
	"github.com/Tangerg/scope/jsonschema"
)

// ForkReducer combines the Fork's input with its branch outputs in
// declaration order; branches therefore return only what they add. Like
// TransformFunc it runs inside the replayed Step, so it must be bounded,
// deterministic and side-effect-free, takes no context, and must never retain
// the slice.
type ForkReducer[I, B, O any] func(input I, branchOutputs []B) (O, error)

type ForkConfig[I, B, O any] struct {
	// ID is unique within the Workflow and remains stable across restoration.
	ID string

	// Branches is a non-empty list in stable declaration order. Every branch
	// accepts I and produces B.
	Branches []Branch

	// MaxConcurrency is the positive number of branches that may run at once.
	// The next one starts as soon as a running one ends.
	MaxConcurrency uint32

	Reduce ForkReducer[I, B, O]
}

// Fork constructs the Stage that runs every Branch on the current value and
// reduces their outputs. Branches share one contract; heterogeneous work can be
// wrapped by child Workflows that expose it.
func Fork[I, B, O any](config ForkConfig[I, B, O]) (Stage, error) {
	if !run.QualifiedName(config.ID).Valid() || len(config.Branches) == 0 || uint64(len(config.Branches)) > math.MaxUint32 ||
		config.MaxConcurrency == 0 || uint64(config.MaxConcurrency) > uint64(len(config.Branches)) || config.Reduce == nil {
		return Stage{}, fmt.Errorf("%w: fork %q requires a qualified ID, a Reduce function, and MaxConcurrency between one and its Branches", ErrInvalidStage, config.ID)
	}
	input, inputErr := jsonschema.For[I]()
	contribution, contributionErr := jsonschema.For[B]()
	output, outputErr := jsonschema.For[O]()
	if err := errors.Join(inputErr, contributionErr, outputErr); err != nil {
		return Stage{}, fmt.Errorf("%w: fork %q schemas: %w", ErrInvalidStage, config.ID, err)
	}
	branches, err := admitBranches(config.Branches, input, contribution)
	if err != nil {
		return Stage{}, fmt.Errorf("%w: fork %q: %w", ErrInvalidStage, config.ID, err)
	}
	reduce, maxConcurrency := config.Reduce, config.MaxConcurrency
	return Stage{
		shape:        StageTopology{ID: config.ID, Kind: StageKindFork, InputSchema: input, OutputSchema: output, MaxConcurrency: maxConcurrency},
		children:     branches,
		runsHostCode: true,
		retainsInput: true,
		open: func(_ cursor, encoded run.Payload) (batch, error) {
			members := make([]member, len(branches))
			for index := range branches {
				members[index] = member{id: branches[index].ID, child: &branches[index].Child, input: encoded}
			}
			return batch{members: members, maxConcurrency: int(maxConcurrency), finish: func(ctx context.Context, outputs []run.Payload) (outcome, error) {
				value, err := encoded.Decode[I]()
				if err != nil {
					return outcome{}, err
				}
				contributions := make([]B, len(outputs))
				for index, contributed := range outputs {
					if err = ctx.Err(); err != nil {
						return outcome{}, err
					}
					if contributions[index], err = contributed.Decode[B](); err != nil {
						return outcome{}, fmt.Errorf("branch %q: %w", branches[index].ID, err)
					}
				}
				reduced, err := reduce(value, contributions)
				if err != nil {
					return outcome{}, fmt.Errorf("reducer: %w", err)
				}
				return conclude(output, reduced)
			}}, nil
		},
	}, nil
}
