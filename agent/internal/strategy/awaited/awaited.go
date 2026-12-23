package awaited

import (
	"fmt"

	"github.com/Tangerg/scope/agent/run"
)

func None(point run.RestorePoint, invalidState error) error {
	for id := range point.Effects {
		return fmt.Errorf("%w: unexpected outstanding Effect %v", invalidState, id)
	}
	return nil
}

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
