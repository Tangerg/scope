package planning

import (
	"fmt"
	"testing"

	"github.com/Tangerg/scope/agent/internal/strategy/awaited"
	"github.com/Tangerg/scope/agent/run"
)

func BenchmarkPlanningObservation(b *testing.B) {
	for _, count := range []int{4, 128} {
		b.Run(fmt.Sprintf("facts_%d", count), func(b *testing.B) {
			facts := make([]Condition, count)
			for index := range facts {
				facts[index] = mustCondition(b, fmt.Sprintf("world.fact_%d", index), TruthTrue)
			}
			observed := mustWorldState(b, facts...)
			config := validationConfig(b)
			config.Goal = mustGoal(b, facts...)
			current := planningValue(validationDefinition(config))
			outcome := planningValue(run.NewSettlement(run.SettlementStatusSucceeded, planningValue(run.EncodePayload(senseResult{WorldState: observed}))))
			request := awaited.From(validationTurn(1))
			reply := validationTurn(2, run.Completion{Effect: request.ID(), Outcome: outcome})
			instance := execution{definition: current}
			input := planningValue(run.EncodePayload("work"))
			b.ReportAllocs()
			for b.Loop() {
				instance.state = executionState{Input: input, Sense: &awaitedSense{Effect: request}}
				next, err := instance.Step(b.Context(), reply)
				if err != nil || next.Kind() != run.TransitionKindComplete {
					b.Fatalf("expected completed goal, got %v, %v", next.Kind(), err)
				}
			}
		})
	}
}
