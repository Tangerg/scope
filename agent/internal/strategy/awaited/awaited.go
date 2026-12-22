// Package awaited binds the Effects a Strategy expects at a restore point.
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
