// Package restore owns the Restore protocol shared by built-in strategies:
// strict state decoding, Definition-consistency validation, and cooperative
// cancellation around that validation.
package restore

import (
	"context"
	"fmt"

	"github.com/Tangerg/scope/agent/run"
)

// Decode requires a non-null strategy state. Admission may rebuild transient
// indexes on that private value. Only the fully admitted state is published.
func Decode[S any](
	ctx context.Context,
	state run.ExecutionState,
	kind string,
	invalidState error,
	admit func(context.Context, *S) error,
) (S, error) {
	var zero S
	if err := ctx.Err(); err != nil {
		return zero, err
	}
	decoded, err := state.Decode[*S](kind)
	if err != nil {
		return zero, fmt.Errorf("%w: %w", invalidState, err)
	}
	if decoded == nil {
		return zero, invalidState
	}
	err = admit(ctx, decoded)
	if ctxErr := ctx.Err(); ctxErr != nil {
		return zero, ctxErr
	}
	if err != nil {
		return zero, err
	}
	return *decoded, nil
}
