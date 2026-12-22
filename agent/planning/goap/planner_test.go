package goap_test

import (
	"context"
	"errors"
	"fmt"
	"math"
	"math/rand/v2"
	"slices"
	"testing"

	"github.com/Tangerg/scope/agent/planning"
	"github.com/Tangerg/scope/agent/planning/goap"
	"github.com/Tangerg/scope/agent/run"
)

func TestPlannerFindsCheapestMultiRoutePlan(t *testing.T) {
	resource := condition(t, "world.resource", planning.TruthTrue)
	done := condition(t, "world.done", planning.TruthTrue)
	problem := mustProblem(t, planning.WorldState{}, goal(t, done),
		action(t, "action.buy", nil, []planning.Condition{resource}, 4),
		action(t, "action.forage", nil, []planning.Condition{resource}, 1),
		action(t, "action.build", []planning.Condition{resource}, []planning.Condition{done}, 1),
		action(t, "action.direct", nil, []planning.Condition{done}, 5),
	)

	plan, found, err := goap.New(goap.Config{}).Plan(t.Context(), problem)
	if err != nil {
		t.Fatal(err)
	}
	if !found || evaluatedCost(t, problem, plan) != 2 || !slices.Equal(plan.Actions(), []string{"action.forage", "action.build"}) {
		t.Fatalf("plan = %v cost=%v found=%t", plan.Actions(), evaluatedCost(t, problem, plan), found)
	}
}

func TestPlannerEvaluatesDynamicCostAtTransitionSource(t *testing.T) {
	unlocked := condition(t, "world.unlocked", planning.TruthTrue)
	done := condition(t, "world.done", planning.TruthTrue)
	dynamic, err := planning.NewAction(planning.ActionConfig{
		Name: "action.fast", Description: "Finish cheaply after unlocking.",
		Effects: []planning.Condition{done},
		Cost: func(state planning.WorldState) (float64, error) {
			if state.Truth("world.unlocked") == planning.TruthTrue {
				return 1, nil
			}
			return 100, nil
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	problem := mustProblem(t, planning.WorldState{}, goal(t, done),
		action(t, "action.unlock", nil, []planning.Condition{unlocked}, 1),
		dynamic,
		action(t, "action.direct", nil, []planning.Condition{done}, 5),
	)
	plan, found, err := goap.New(goap.Config{}).Plan(t.Context(), problem)
	if err != nil {
		t.Fatal(err)
	}
	if !found || evaluatedCost(t, problem, plan) != 2 || !slices.Equal(plan.Actions(), []string{"action.unlock", "action.fast"}) {
		t.Fatalf("plan = %v cost=%v found=%t", plan.Actions(), evaluatedCost(t, problem, plan), found)
	}
}

func TestPlannerExpandsOnlyTheCheapestPathToAState(t *testing.T) {
	prepared := condition(t, "world.prepared", planning.TruthTrue)
	resource := condition(t, "world.resource", planning.TruthTrue)
	done := condition(t, "world.done", planning.TruthTrue)
	problem := mustProblem(t, planning.WorldState{}, goal(t, done),
		action(t, "action.expensive_resource", nil, []planning.Condition{prepared, resource}, 9),
		action(t, "action.prepare", nil, []planning.Condition{prepared}, 1),
		action(t, "action.cheap_resource", []planning.Condition{prepared}, []planning.Condition{resource}, 1),
		action(t, "action.finish", []planning.Condition{resource}, []planning.Condition{done}, 10),
	)

	// The obsolete cost-9 route reaches the frontier head before the cost-12 goal.
	planner := goap.New(goap.Config{MaxExpansions: run.NewQuota(4)})
	plan, found, err := planner.Plan(t.Context(), problem)
	if err != nil {
		t.Fatal(err)
	}
	want := []string{"action.prepare", "action.cheap_resource", "action.finish"}
	if !found || evaluatedCost(t, problem, plan) != 12 || !slices.Equal(plan.Actions(), want) {
		t.Fatalf("plan = %v cost=%v found=%t", plan.Actions(), evaluatedCost(t, problem, plan), found)
	}
}

func TestPlannerPreservesDeclarationOrderForEqualCostRoutes(t *testing.T) {
	done := condition(t, "world.done", planning.TruthTrue)
	problem := mustProblem(t, planning.WorldState{}, goal(t, done),
		action(t, "action.first", nil, []planning.Condition{done}, 1),
		action(t, "action.second", nil, []planning.Condition{done}, 1),
	)
	plan, found, err := goap.New(goap.Config{}).Plan(t.Context(), problem)
	if err != nil {
		t.Fatal(err)
	}
	if !found || !slices.Equal(plan.Actions(), []string{"action.first"}) {
		t.Fatalf("plan = %v found=%t", plan.Actions(), found)
	}
}

func TestPlannerDistinguishesSatisfiedUnreachableAndBoundedSearch(t *testing.T) {
	done := condition(t, "world.done", planning.TruthTrue)
	key := condition(t, "world.key", planning.TruthTrue)
	// A one-node budget still answers both questions that need no expansion.
	for _, config := range []goap.Config{{}, {MaxGeneratedNodes: run.NewQuota(1)}} {
		t.Run("already satisfied", func(t *testing.T) {
			problem := mustProblem(t, world(t, done), goal(t, done))
			plan, found, err := goap.New(config).Plan(t.Context(), problem)
			if err != nil || !found || len(plan.Actions()) != 0 || evaluatedCost(t, problem, plan) != 0 {
				t.Fatalf("plan=%v found=%t error=%v", plan, found, err)
			}
		})
		t.Run("unreachable", func(t *testing.T) {
			problem := mustProblem(t, planning.WorldState{}, goal(t, done),
				action(t, "action.finish", []planning.Condition{key}, []planning.Condition{done}, 1),
			)
			_, found, err := goap.New(config).Plan(t.Context(), problem)
			if err != nil || found {
				t.Fatalf("found=%t error=%v", found, err)
			}
		})
	}
	t.Run("expansion limit", func(t *testing.T) {
		ready := condition(t, "world.ready", planning.TruthTrue)
		problem := mustProblem(t, planning.WorldState{}, goal(t, done),
			action(t, "action.prepare", nil, []planning.Condition{ready}, 1),
			action(t, "action.finish", []planning.Condition{ready}, []planning.Condition{done}, 1),
		)
		_, found, err := goap.New(goap.Config{MaxExpansions: run.NewQuota(1)}).Plan(t.Context(), problem)
		if found || !errors.Is(err, goap.ErrExpansionLimitExceeded) {
			t.Fatalf("found=%t error=%v", found, err)
		}
	})
	t.Run("no generated nodes", func(t *testing.T) {
		problem := mustProblem(t, planning.WorldState{}, goal(t, done), action(t, "action.finish", nil, []planning.Condition{done}, 1))
		_, found, err := goap.New(goap.Config{MaxGeneratedNodes: run.NewQuota(0)}).Plan(t.Context(), problem)
		if found || !errors.Is(err, goap.ErrGeneratedNodeLimitExceeded) {
			t.Fatalf("zero node allowance: found=%t error=%v", found, err)
		}
	})
}

func TestPlannerRejectsInvalidActionCosts(t *testing.T) {
	done := condition(t, "world.done", planning.TruthTrue)
	cause := errors.New("cost sentinel")
	tests := []struct {
		name string
		cost planning.CostFunc
		want error
	}{
		{name: "negative", cost: planning.FixedCost(-1), want: planning.ErrInvalidActionCost},
		{name: "nan", cost: planning.FixedCost(math.NaN()), want: planning.ErrInvalidActionCost},
		{name: "infinite", cost: planning.FixedCost(math.Inf(1)), want: planning.ErrInvalidActionCost},
		{name: "error", cost: func(planning.WorldState) (float64, error) { return 0, cause }, want: cause},
		{name: "panic", cost: func(planning.WorldState) (float64, error) { panic(cause) }, want: cause},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			invalid, err := planning.NewAction(planning.ActionConfig{
				Name: "action.invalid", Description: "Expose an invalid cost.",
				Effects: []planning.Condition{done}, Cost: test.cost,
			})
			if err != nil {
				t.Fatal(err)
			}
			problem := mustProblem(t, planning.WorldState{}, goal(t, done), invalid)
			_, found, err := goap.New(goap.Config{}).Plan(t.Context(), problem)
			if found || !errors.Is(err, planning.ErrInvalidActionCost) || !errors.Is(err, test.want) {
				t.Fatalf("found=%t error=%v", found, err)
			}
		})
	}
}

func TestPlannerHonorsCancellation(t *testing.T) {
	done := condition(t, "world.done", planning.TruthTrue)
	problem := mustProblem(t, planning.WorldState{}, goal(t, done),
		action(t, "action.finish", nil, []planning.Condition{done}, 1),
	)
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	_, found, err := goap.New(goap.Config{}).Plan(ctx, problem)
	if found || !errors.Is(err, context.Canceled) {
		t.Fatalf("found=%t error=%v", found, err)
	}
}

func TestPlannerBoundsGeneratedNodesIndependentlyOfExpansions(t *testing.T) {
	done := condition(t, "world.done", planning.TruthTrue)
	var actions []planning.Action
	for index := range 32 {
		fact := condition(t, fmt.Sprintf("world.branch_%d", index), planning.TruthTrue)
		actions = append(actions, action(t, fmt.Sprintf("action.branch_%d", index), nil, []planning.Condition{fact}, 1))
	}
	actions = append(actions, action(t, "action.finish", nil, []planning.Condition{done}, 100))
	problem := mustProblem(t, planning.WorldState{}, goal(t, done), actions...)
	_, found, err := goap.New(goap.Config{MaxExpansions: run.NewQuota(1), MaxGeneratedNodes: run.NewQuota(8)}).Plan(t.Context(), problem)
	if found || !errors.Is(err, goap.ErrGeneratedNodeLimitExceeded) || errors.Is(err, goap.ErrExpansionLimitExceeded) {
		t.Fatalf("found=%t error=%v", found, err)
	}
}

func TestPlannerCountsCheaperReplacementNodes(t *testing.T) {
	done := condition(t, "world.done", planning.TruthTrue)
	problem := mustProblem(t, planning.WorldState{}, goal(t, done),
		action(t, "action.expensive", nil, []planning.Condition{done}, 3),
		action(t, "action.cheaper", nil, []planning.Condition{done}, 2),
		action(t, "action.cheapest", nil, []planning.Condition{done}, 1),
	)
	for _, limit := range []uint32{1, 2, 3, 4} {
		plan, found, err := goap.New(goap.Config{MaxGeneratedNodes: run.NewQuota(uint64(limit))}).Plan(t.Context(), problem)
		if limit < 4 {
			if found || !errors.Is(err, goap.ErrGeneratedNodeLimitExceeded) {
				t.Fatalf("limit=%d found=%t error=%v", limit, found, err)
			}
		} else if err != nil || !found || evaluatedCost(t, problem, plan) != 1 || !slices.Equal(plan.Actions(), []string{"action.cheapest"}) {
			t.Fatalf("limit=%d plan=%v found=%t error=%v", limit, plan, found, err)
		}
	}
}

// The Planner packs states its own way; the Action and WorldState rules decide
// whether that packing lost or invented a route.
func TestPlannerMatchesExhaustiveSearchOverActionPredictions(t *testing.T) {
	const keys, problems = 5, 2000
	planned, unreachable := 0, 0
	for seed := range uint64(problems) {
		random := rand.New(rand.NewPCG(seed, 0))
		draw := func(chance float64) []planning.Condition {
			var drawn []planning.Condition
			for key := range keys {
				if random.Float64() < chance {
					truth := []planning.Truth{planning.TruthFalse, planning.TruthTrue}[random.IntN(2)]
					drawn = append(drawn, condition(t, fmt.Sprintf("fact.%d", key), truth))
				}
			}
			return drawn
		}
		var actions []planning.Action
		for index := range 6 {
			base := float64(random.IntN(4))
			candidate, err := planning.NewAction(planning.ActionConfig{
				Name: fmt.Sprintf("action.%d", index), Description: "Change random facts.",
				Preconditions: draw(0.3), Effects: draw(0.4),
				Cost: func(state planning.WorldState) (float64, error) {
					if state.Truth("fact.0") == planning.TruthUnknown {
						return base + 2, nil
					}
					return base, nil
				},
			})
			if err == nil {
				actions = append(actions, candidate)
			}
		}
		wanted := draw(0.4)
		if len(wanted) == 0 {
			continue
		}
		problem := mustProblem(t, world(t, draw(0.6)...), goal(t, wanted...), actions...)
		want, reachable := cheapestPredictedCost(t, problem)
		plan, found, err := goap.New(goap.Config{}).Plan(t.Context(), problem)
		if err != nil || found != reachable {
			t.Fatalf("seed %d: found=%t error=%v, want found=%t", seed, found, err, reachable)
		}
		if !found {
			unreachable++
			continue
		}
		if len(plan.Actions()) > 1 {
			planned++
		}
		if got := evaluatedCost(t, problem, plan); got != want {
			t.Fatalf("seed %d: plan %v costs %v, want %v", seed, plan.Actions(), got, want)
		}
	}
	if unreachable < problems/20 || planned < problems/20 {
		t.Fatalf("compared %d plans and %d unreachable goals; the comparison is one-sided", planned, unreachable)
	}
}

func cheapestPredictedCost(t *testing.T, problem planning.Problem) (float64, bool) {
	t.Helper()
	initial := problem.InitialState()
	costs := map[string]float64{initial.Key(): 0}
	cheapest := math.Inf(1)
	for pending := []planning.WorldState{initial}; len(pending) > 0; pending = pending[1:] {
		source := pending[0]
		reached := costs[source.Key()]
		if problem.Goal().SatisfiedBy(source) {
			cheapest = min(cheapest, reached)
		}
		for action := range problem.Actions() {
			next, applicable := action.Predict(source)
			if !applicable {
				continue
			}
			edge, err := action.Cost(source)
			if err != nil {
				t.Fatal(err)
			}
			if known, seen := costs[next.Key()]; !seen || reached+edge < known {
				costs[next.Key()] = reached + edge
				pending = append(pending, next)
			}
		}
	}
	return cheapest, !math.IsInf(cheapest, 1)
}

func condition(t testing.TB, key string, truth planning.Truth) planning.Condition {
	t.Helper()
	value, err := planning.NewCondition(key, truth)
	if err != nil {
		t.Fatal(err)
	}
	return value
}

func world(t testing.TB, conditions ...planning.Condition) planning.WorldState {
	t.Helper()
	value, err := planning.NewWorldState(conditions...)
	if err != nil {
		t.Fatal(err)
	}
	return value
}

func goal(t testing.TB, conditions ...planning.Condition) planning.Goal {
	t.Helper()
	value, err := planning.NewGoal(planning.GoalConfig{
		Name: "goal.test", Description: "Reach the test goal.", Conditions: conditions,
	})
	if err != nil {
		t.Fatal(err)
	}
	return value
}

func action(
	t testing.TB,
	name string,
	preconditions []planning.Condition,
	effects []planning.Condition,
	cost float64,
) planning.Action {
	t.Helper()
	value, err := planning.NewAction(planning.ActionConfig{
		Name: name, Description: "Apply " + name + ".",
		Preconditions: preconditions, Effects: effects, Cost: planning.FixedCost(cost),
	})
	if err != nil {
		t.Fatal(err)
	}
	return value
}

func mustProblem(
	t testing.TB,
	initial planning.WorldState,
	goal planning.Goal,
	actions ...planning.Action,
) planning.Problem {
	t.Helper()
	problem, err := planning.NewProblem(initial, goal, actions...)
	if err != nil {
		t.Fatal(err)
	}
	return problem
}

func TestPlannerStopsExpansionWhenCostCancelsContext(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	done := condition(t, "world.done", planning.TruthTrue)
	calls := 0
	var actions []planning.Action
	for _, name := range []string{"action.first", "action.second"} {
		candidate, err := planning.NewAction(planning.ActionConfig{
			Name: name, Description: "Cancel during one expansion.", Effects: []planning.Condition{done},
			Cost: func(planning.WorldState) (float64, error) { calls++; cancel(); return 1, nil },
		})
		if err != nil {
			t.Fatal(err)
		}
		actions = append(actions, candidate)
	}
	problem := mustProblem(t, planning.WorldState{}, goal(t, done), actions...)
	if _, found, err := goap.New(goap.Config{}).Plan(ctx, problem); found || !errors.Is(err, context.Canceled) {
		t.Fatalf("canceled expansion = found:%t error:%v", found, err)
	}
	if calls != 1 {
		t.Fatalf("cost callbacks after cancellation: %d", calls)
	}
}

func evaluatedCost(t *testing.T, problem planning.Problem, plan planning.Plan) float64 {
	t.Helper()
	cost, err := problem.EvaluatePlan(t.Context(), plan)
	if err != nil {
		t.Fatal(err)
	}
	return cost
}

func TestPlannerDoesNotChargeStaleFrontierEntriesAsExpansions(t *testing.T) {
	resource := condition(t, "world.resource", planning.TruthTrue)
	missing := condition(t, "world.missing", planning.TruthTrue)
	done := condition(t, "world.done", planning.TruthTrue)
	problem := mustProblem(t, planning.WorldState{}, goal(t, done),
		action(t, "expensive", nil, []planning.Condition{resource}, 5),
		action(t, "cheaper", nil, []planning.Condition{resource}, 1),
		action(t, "blocked", []planning.Condition{missing}, []planning.Condition{done}, 1),
	)
	_, found, err := goap.New(goap.Config{MaxExpansions: run.NewQuota(2)}).Plan(t.Context(), problem)
	if found || err != nil {
		t.Fatalf("stale node exhausted the budget instead of completing the search: found=%t, %v", found, err)
	}
}

func TestPlannerRejectsInvalidProblemsAndCumulativeCostOverflow(t *testing.T) {
	if _, found, err := goap.New(goap.Config{}).Plan(t.Context(), planning.Problem{}); found || !errors.Is(err, planning.ErrInvalidProblem) {
		t.Fatalf("invalid problem produced a plan: found=%t, %v", found, err)
	}
	ready := condition(t, "world.ready", planning.TruthTrue)
	done := condition(t, "world.done", planning.TruthTrue)
	problem := mustProblem(t, planning.WorldState{}, goal(t, done),
		action(t, "prepare", nil, []planning.Condition{ready}, math.MaxFloat64),
		action(t, "finish", []planning.Condition{ready}, []planning.Condition{done}, math.MaxFloat64),
	)
	if _, found, err := goap.New(goap.Config{}).Plan(t.Context(), problem); found || !errors.Is(err, planning.ErrInvalidActionCost) {
		t.Fatalf("overflow became a usable plan: found=%t, %v", found, err)
	}
}

func TestGoalProducersMatchTruthAndSkipSatisfiedPredictions(t *testing.T) {
	ready := condition(t, "a.ready", planning.TruthTrue)
	missing := condition(t, "b.blocked", planning.TruthFalse)
	blocked := condition(t, "b.blocked", planning.TruthTrue)
	done := condition(t, "c.done", planning.TruthTrue)
	initial := world(t, ready)
	target := goal(t, ready, missing, done)
	noop, err := planning.NewAction(planning.ActionConfig{
		Name: "ensure", Description: "Already ready.", Effects: []planning.Condition{ready},
		Cost: func(planning.WorldState) (float64, error) {
			t.Fatal("a self-loop evaluated its cost")
			return 0, nil
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	opposite := action(t, "block", nil, []planning.Condition{blocked, done}, 1)
	limited := goap.New(goap.Config{MaxExpansions: run.NewQuota(0)})
	if _, found, planErr := limited.Plan(t.Context(), mustProblem(t, initial, target, noop, opposite)); found || planErr != nil {
		t.Fatalf("opposite truth started the search: found=%t err=%v", found, planErr)
	}
	reach := action(t, "complete", []planning.Condition{ready}, []planning.Condition{missing, done}, 1)
	problem := mustProblem(t, initial, target, noop, reach)
	planner := goap.New(goap.Config{MaxExpansions: run.NewQuota(2), MaxGeneratedNodes: run.NewQuota(2)})
	plan, found, err := planner.Plan(t.Context(), problem)
	if err != nil || !found || !slices.Equal(plan.Actions(), []string{"complete"}) {
		t.Fatalf("one producer should cover both outstanding facts: plan=%v found=%t err=%v", plan.Actions(), found, err)
	}
}
