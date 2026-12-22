package goap_test

import (
	"fmt"
	"testing"

	"github.com/Tangerg/scope/agent/planning"
	"github.com/Tangerg/scope/agent/planning/goap"
	"github.com/Tangerg/scope/agent/run"
)

// Each state has one applicable successor, so growth measures framework work
// across a fixed route rather than an exponentially growing search space.
func BenchmarkPlannerChain(b *testing.B) {
	for _, count := range []int{8, 32, 128} {
		b.Run(fmt.Sprintf("actions_%d", count), func(b *testing.B) {
			problem := chainProblem(b, count)
			planner := goap.New(goap.Config{})
			b.ReportAllocs()
			for b.Loop() {
				plan, found, err := planner.Plan(b.Context(), problem)
				if err != nil || !found || len(plan.Actions()) != count {
					b.Fatalf("invalid chain result: found=%t err=%v", found, err)
				}
			}
		})
	}
}

func chainProblem(b *testing.B, count int) planning.Problem {
	b.Helper()
	truths := make([]planning.Condition, count)
	facts := make([]planning.Condition, count)
	actions := make([]planning.Action, count)
	for index := range count {
		key := fmt.Sprintf("fact.%03d", index)
		var err error
		truths[index], err = planning.NewCondition(key, planning.TruthTrue)
		if err != nil {
			b.Fatal(err)
		}
		facts[index], err = planning.NewCondition(key, planning.TruthFalse)
		if err != nil {
			b.Fatal(err)
		}
		required := []planning.Condition{facts[index]}
		if index > 0 {
			required = append(required, truths[index-1])
		}
		actions[index], err = planning.NewAction(planning.ActionConfig{
			Name: fmt.Sprintf("action.%03d", index), Description: "Advance the chain.",
			Preconditions: required, Effects: []planning.Condition{truths[index]},
		})
		if err != nil {
			b.Fatal(err)
		}
	}
	initial, err := planning.NewWorldState(facts...)
	if err != nil {
		b.Fatal(err)
	}
	goal, err := planning.NewGoal(planning.GoalConfig{
		Name: "goal.complete", Description: "Complete the chain.", Conditions: truths[count-1:],
	})
	if err != nil {
		b.Fatal(err)
	}
	problem, err := planning.NewProblem(initial, goal, actions...)
	if err != nil {
		b.Fatal(err)
	}
	return problem
}

// All but one goal truth have producers. Search must stop before opening the
// exponentially large frontier of partial solutions.
func BenchmarkPlannerMissingProducer(b *testing.B) {
	for _, count := range []int{4, 32, 128} {
		b.Run(fmt.Sprint(count), func(b *testing.B) {
			var facts []planning.Condition
			var actions []planning.Action
			for i := range count {
				fact := condition(b, fmt.Sprintf("fact.%03d", i), planning.TruthTrue)
				facts = append(facts, fact)
				actions = append(actions, action(b, fmt.Sprintf("produce.%03d", i), nil, []planning.Condition{fact}, 1))
			}
			facts = append(facts, condition(b, "missing", planning.TruthFalse))
			problem := mustProblem(b, planning.WorldState{}, goal(b, facts...), actions...)
			planner := goap.New(goap.Config{MaxExpansions: run.NewQuota(1)})
			b.ReportAllocs()
			for b.Loop() {
				if _, found, err := planner.Plan(b.Context(), problem); found || err != nil {
					b.Fatalf("missing producer entered search: found=%t err=%v", found, err)
				}
			}
		})
	}
}

// Applicable actions can be idempotent on the current observation.
func BenchmarkPlannerSatisfiedEffects(b *testing.B) {
	for _, count := range []int{4, 32, 128} {
		b.Run(fmt.Sprint(count), func(b *testing.B) {
			var facts []planning.Condition
			var actions []planning.Action
			for i := range count {
				fact := condition(b, fmt.Sprintf("fact.%03d", i), planning.TruthTrue)
				facts = append(facts, fact)
				actions = append(actions, action(b, fmt.Sprintf("ensure.%03d", i), nil, []planning.Condition{fact}, 1))
			}
			done := condition(b, "goal.done", planning.TruthTrue)
			actions = append(actions, action(b, "finish", nil, []planning.Condition{done}, 1))
			problem := mustProblem(b, world(b, facts...), goal(b, done), actions...)
			planner := goap.New(goap.Config{})
			b.ReportAllocs()
			for b.Loop() {
				plan, found, err := planner.Plan(b.Context(), problem)
				if !found || err != nil || len(plan.Actions()) != 1 {
					b.Fatalf("unexpected plan: found=%t err=%v", found, err)
				}
			}
		})
	}
}

// Independent goal facts can be produced in any order, so the search visits
// every subset of them before the last one completes the goal.
func BenchmarkPlannerIndependentGoals(b *testing.B) {
	for _, count := range []int{4, 8, 12} {
		b.Run(fmt.Sprint(count), func(b *testing.B) {
			var facts []planning.Condition
			var actions []planning.Action
			for i := range count {
				fact := condition(b, fmt.Sprintf("fact.%03d", i), planning.TruthTrue)
				facts = append(facts, fact)
				actions = append(actions, action(b, fmt.Sprintf("produce.%03d", i), nil, []planning.Condition{fact}, 1))
			}
			problem := mustProblem(b, planning.WorldState{}, goal(b, facts...), actions...)
			planner := goap.New(goap.Config{})
			b.ReportAllocs()
			for b.Loop() {
				plan, found, err := planner.Plan(b.Context(), problem)
				if !found || err != nil || len(plan.Actions()) != count {
					b.Fatalf("unexpected plan: found=%t err=%v", found, err)
				}
			}
		})
	}
}
