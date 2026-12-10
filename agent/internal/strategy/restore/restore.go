// Package restore owns the Restore protocol shared by built-in strategies:
// strict state decoding, Definition-consistency validation, and cooperative
// cancellation around that validation.
package restore

import (
	"context"
	"fmt"

	"github.com/Tangerg/scope/agent/run"
)

// Decode returns state of kind only after validate accepts it. Decoding errors
// wrap invalidState; validation errors are returned unchanged, except that
// cancellation is reported as itself.
func Decode[S any](
	ctx context.Context,
	state run.ExecutionState,
	kind string,
	invalidState error,
	validate func(context.Context, S) error,
) (S, error) {
	var zero S
	if err := ctx.Err(); err != nil {
		return zero, err
	}
	decoded, err := state.Decode[S](kind)
	if err != nil {
		return zero, fmt.Errorf("%w: %w", invalidState, err)
	}
	err = validate(ctx, decoded)
	if ctxErr := ctx.Err(); ctxErr != nil {
		return zero, ctxErr
	}
	if err != nil {
		return zero, err
	}
	return decoded, nil
}
