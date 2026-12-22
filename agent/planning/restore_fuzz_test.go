package planning

import (
	"testing"

	"github.com/Tangerg/scope/agent/internal/conformancetest"
	"github.com/Tangerg/scope/agent/internal/strategy/child"
	"github.com/Tangerg/scope/agent/run"
	"github.com/Tangerg/scope/agent/run/runtest"
)

func FuzzPlanningRestoreRoundTrip(f *testing.F) {
	config := validationConfig(f)
	definition := planningValue(validationDefinition(config))
	input := planningValue(run.EncodePayload("task"))
	seeds := []executionState{
		{WorldState: validationWorld(f), Sensing: true, Child: child.Pending()},
		{WorldState: validationWorld(f), Action: config.Actions[0].Action.Name(), Child: child.Pending()},
	}
	states := make([]run.RestorePoint, len(seeds))
	for index, seed := range seeds {
		states[index] = runtest.RestorePoint(input, run.ExecutionState{}, validationTurn(1).Process, validationTurn(uint64(index+1)).EffectID(0).Position())
		states[index].State = planningValue(seed.snapshot())
		if _, err := definition.Restore(f.Context(), states[index]); err != nil {
			f.Fatalf("seed %d is not a restorable state: %v", index, err)
		}
	}
	conformancetest.FuzzRestoreRoundTrip(f, definition, executionStateKind, states...)
}
