// Package awaited binds the Effects a Strategy expects at a restore point
// and matches a Step that accepts a single Completion.
package awaited

import (
	"fmt"

	"github.com/Tangerg/scope/agent/run"
)

// None requires a phase with no outstanding operations, including receipts
// already delivered to the inbox but not yet consumed by a Step.
func None(point run.RestorePoint, invalidState error) error {
	for id := range point.Effects {
		return fmt.Errorf("%w: unexpected outstanding Effect %v", invalidState, id)
	}
	return nil
}

// Single binds a Strategy awaiting one dispatcher operation to its original
// Step even when intervening Steps accepted steering before the Completion.
func Single(point run.RestorePoint, invalidState error) (run.EffectID, error) {
	var single run.EffectID
	for id := range point.Effects {
		if single.Valid() || id.Index != 0 {
			return run.EffectID{}, invalidState
		}
		single = id
	}
	if !single.Valid() {
		return run.EffectID{}, fmt.Errorf("%w: missing outstanding Effect", invalidState)
	}
	return single, nil
}

// Settlement reads the settlement from messages, which must be
// exactly its Completion. A failed settlement returns its Failure; a
// successful one decodes its payload as T. Every protocol violation wraps
// invalidProtocol.
func Settlement[T any](expected run.EffectID, messages run.Inbox, invalidProtocol error) (T, *run.Failure, error) {
	var zero T
	if messages.Len() != 1 {
		return zero, nil, fmt.Errorf("%w: exactly the awaited Completion is required", invalidProtocol)
	}
	completion, ok := messages.At(0).(run.Completion)
	if !ok || completion.Effect != expected {
		return zero, nil, fmt.Errorf("%w: message does not settle the awaited Effect", invalidProtocol)
	}
	if failure, failed := completion.Outcome.Failure(); failed {
		return zero, &failure, nil
	}
	value, err := completion.Outcome.Payload().Decode[T]()
	if err != nil {
		return zero, nil, fmt.Errorf("%w: decode settlement: %w", invalidProtocol, err)
	}
	return value, nil, nil
}
