package planning

import (
	"testing"

	"github.com/Tangerg/scope/agent/internal/conformancetest"
	"github.com/Tangerg/scope/agent/internal/strategy/awaited"
	"github.com/Tangerg/scope/agent/run"
)

func FuzzPlanningRestoreRoundTrip(f *testing.F) {
	config := validationConfig(f)
	definition := planningValue(validationDefinition(config))
	input := planningValue(run.EncodePayload("task"))
	seeds := []executionState{
		{Input: input, WorldState: validationWorld(f), Sense: &awaitedSense{Effect: awaited.From(validationTurn(1))}},
		{Input: input, WorldState: validationWorld(f), Action: &awaitedAction{Name: config.Actions[0].Action().Name(), Effect: awaited.From(validationTurn(2))}},
	}
	states := make([]run.ExecutionState, len(seeds))
	for index, seed := range seeds {
		states[index] = planningValue(seed.snapshot())
		if _, err := definition.Restore(f.Context(), states[index]); err != nil {
			f.Fatalf("seed %d is not a restorable state: %v", index, err)
		}
	}
	conformancetest.FuzzRestoreRoundTrip(f, definition, executionStateKind, states...)
}
