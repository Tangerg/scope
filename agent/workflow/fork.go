package workflow

import (
	"context"
	"errors"
	"fmt"
	"math"

	"github.com/Tangerg/scope/agent/run"
	"github.com/Tangerg/scope/jsonschema"
)

// ForkReducer combines the input of a Fork with the outputs of its branches, in
// the order of Branches. It keeps the rules for Step callbacks of
// [github.com/Tangerg/scope/agent].
type ForkReducer[I, B, O any] func(input I, branchOutputs []B) (O, error)

type ForkConfig[I, B, O any] struct {
	ID string

	// Branches take an I and return a B. At least one is required.
	Branches []Branch

	// MaxConcurrency bounds the branches that run at once and must be positive.
	MaxConcurrency uint32

	Reduce ForkReducer[I, B, O]
}

// Fork returns the Stage that runs every Branch on the current value and
// reduces their outputs.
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
			return batch{members: branchMembers(branches, encoded), maxConcurrency: int(maxConcurrency), finish: func(ctx context.Context, results []AttemptResult[run.Payload]) (outcome, error) {
				value, err := encoded.Decode[I]()
				if err != nil {
					return outcome{}, err
				}
				contributions := make([]B, len(results))
				for index, result := range results {
					if err = ctx.Err(); err != nil {
						return outcome{}, err
					}
					contributed, _ := result.Termination.Output()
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
