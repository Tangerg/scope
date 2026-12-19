package planning

import (
	"context"
	"fmt"
	"testing"

	"github.com/Tangerg/scope/agent/internal/strategy/awaited"
	"github.com/Tangerg/scope/agent/run"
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
				Sense: &awaitedSense{Effect: awaited.From(validationTurn(1))},
			}
			b.ReportAllocs()
			for b.Loop() {
				recovered := execution{definition: definition, state: captured, excluded: make(excludedActions)}
				if err := captured.restore(b.Context(), definition, recovered.excluded); err != nil {
					b.Fatal(err)
				}
				problem := recovered.problem()
				if len(problem.Actions()) != 0 {
					b.Fatalf("problem = %+v", problem)
				}
			}
		})
	}
}
