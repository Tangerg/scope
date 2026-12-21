package planning

import (
	"testing"

	"github.com/Tangerg/scope/agent/internal/conformancetest"
	"github.com/Tangerg/scope/agent/run"
	"github.com/Tangerg/scope/agent/run/runtest"
)

func FuzzPlanningRestoreRoundTrip(f *testing.F) {
	config := validationConfig(f)
	definition := planningValue(validationDefinition(config))
	input := planningValue(run.EncodePayload("task"))
	seeds := []executionState{
		{Input: input, WorldState: validationWorld(f), Sense: &awaitedSense{}},
		{Input: input, WorldState: validationWorld(f), Action: &awaitedAction{Name: config.Actions[0].Action().Name()}},
	}
	states := make([]run.RestorePoint, len(seeds))
	for index, seed := range seeds {
		states[index] = runtest.RestorePoint(run.ExecutionState{}, validationTurn(1).Process, validationTurn(uint64(index+1)).EffectID(0).Position())
		states[index].State = planningValue(seed.snapshot())
		if _, err := definition.Restore(f.Context(), states[index]); err != nil {
			f.Fatalf("seed %d is not a restorable state: %v", index, err)
		}
	}
	conformancetest.FuzzRestoreRoundTrip(f, definition, executionStateKind, states...)
}
