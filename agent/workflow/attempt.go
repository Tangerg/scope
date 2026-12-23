package workflow

import (
	"context"
	"errors"
	"fmt"

	"github.com/Tangerg/scope/agent/run"
	"github.com/Tangerg/scope/jsonschema"
)

// Attempt constructs the Stage that runs child on the current value and outputs
// how that went. The Workflow goes on whether child completed, failed, was
// stopped, or never started.
func Attempt[I any](id string, child run.ChildBinding) (Stage, error) {
	if !run.QualifiedName(id).Valid() || !child.Valid() {
		return Stage{}, fmt.Errorf("%w: attempt %q requires a qualified ID and a bound child", ErrInvalidStage, id)
	}
	input, inputErr := jsonschema.For[I]()
	output, outputErr := jsonschema.For[AttemptResult[I]]()
	if err := errors.Join(inputErr, outputErr); err != nil {
		return Stage{}, fmt.Errorf("%w: attempt %q schemas: %w", ErrInvalidStage, id, err)
	}
	if !input.Equal(child.Program.Descriptor().InputSchema()) {
		return Stage{}, fmt.Errorf("%w: attempt %q child schema mismatch", ErrInvalidStage, id)
	}
	return Stage{
		shape:        StageTopology{ID: id, Kind: StageKindAttempt, InputSchema: input, OutputSchema: output},
		children:     []Branch{{Child: child}},
		retainsInput: true,
		open: func(_ cursor, encoded run.Payload) (batch, error) {
			return batch{
				members: []member{{child: &child, input: encoded}}, maxConcurrency: 1, need: needAnswer,
				finish: func(_ context.Context, results []AttemptResult[run.Payload]) (outcome, error) {
					value, err := run.EncodePayload(results[0])
					return outcome{value: value}, err
				},
			}, nil
		},
	}, nil
}
