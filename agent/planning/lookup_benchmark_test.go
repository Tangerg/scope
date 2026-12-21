package planning

import (
	"context"
	"fmt"
	"testing"

	"github.com/Tangerg/scope/agent/run"
	"github.com/Tangerg/scope/agent/run/runtest"
	"github.com/Tangerg/scope/jsonschema"
)

func BenchmarkActionHistory(b *testing.B) {
	for _, count := range []int{16, 64, 256, 1024} {
		b.Run(fmt.Sprint(count), func(b *testing.B) {
			fact, err := NewCondition("world.done", TruthTrue)
			if err != nil {
				b.Fatal(err)
			}
			goal, err := NewGoal(GoalConfig{Name: "goal.done", Description: "Finish work.", Conditions: []Condition{fact}})
			if err != nil {
				b.Fatal(err)
			}
			schema, err := jsonschema.For[string]()
			if err != nil {
				b.Fatal(err)
			}
			bindings := make([]ActionBinding, count)
			executor := ActionExecutorFunc(func(context.Context, ActionRequest) (ActionResult, error) { return ActionSucceeded(), nil })
			attempts := make([]Attempt, count)
			for index := range count {
				name := fmt.Sprintf("action.%04d", index)
				action, actionErr := NewAction(ActionConfig{Name: name, Description: "Finish work.", Effects: []Condition{fact}})
				if actionErr != nil {
					b.Fatal(actionErr)
				}
				bindings[index] = planningValue(NewDispatcherBinding(DispatcherBindingConfig{Action: action, Executor: executor}))
				attempts[index] = Attempt{ActionName: run.QualifiedName(name), Status: AttemptFailed, Diagnostic: "operation failed"}
			}
			config := Config{Revision: "benchmark", Actions: bindings, Sensor: SensorFunc(func(context.Context, SenseRequest) (WorldState, error) { return WorldState{}, nil }), Name: "benchmark.planning", Description: "Measure action history admission.", Goal: goal, MaxActionAttempts: run.NewQuota(uint64(count)), Planner: PlannerFunc(func(context.Context, Problem) (Plan, bool, error) { return Plan{}, false, nil })}
			binding, err := config.binding(schema)
			if err != nil {
				b.Fatal(err)
			}
			definition := binding.Definition.(*definition)
			captured := executionState{
				Input: planningValue(run.EncodePayload("work")), Attempts: attempts,
				Sense: &awaitedSense{},
			}
			sense := validationTurn(uint64(2*count + 1)).EffectID(0)
			point := runtest.RestorePoint(planningValue(captured.snapshot()), sense.Process, sense.Position())
			b.ReportAllocs()
			for b.Loop() {
				recovered := planningValue(definition.Restore(b.Context(), point)).(*execution)
				problem := recovered.problem()
				for range problem.Actions() {
					b.Fatalf("problem = %+v", problem)
				}
			}
		})
	}
}
