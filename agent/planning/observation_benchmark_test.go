package planning

import (
	"fmt"
	"testing"

	"github.com/Tangerg/scope/agent/internal/strategy/child"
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
			instance := execution{definition: current, input: planningValue(run.EncodePayload("work")), state: executionState{Sensing: true}}
			process := planningValue(validationTurn(1).Process.Child(planningValue(instance.state.childKey())))
			reply := validationTurn(2, run.Exit{Child: process, Termination: completedWith(observed)})
			b.ReportAllocs()
			for b.Loop() {
				instance.state = executionState{Sensing: true, Child: child.Running(process)}
				next, err := instance.Step(b.Context(), reply)
				if err != nil || next.Kind() != run.TransitionKindComplete {
					b.Fatalf("expected completed goal, got %v, %v", next.Kind(), err)
				}
			}
		})
	}
}
