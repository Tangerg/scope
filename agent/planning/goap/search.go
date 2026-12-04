package goap

import (
	"container/heap"
	"context"
	"fmt"
	"math"
	"slices"

	"github.com/Tangerg/scope/agent/planning"
	"github.com/Tangerg/scope/agent/run"
)

// Paths retain the chosen actions and their cost after the frontier releases the world states.
type path struct {
	previous *path
	action   string
	cost     float64
}

func (p *path) plan(ctx context.Context) (planning.Plan, error) {
	var names []string
	for step := p; step.previous != nil; step = step.previous {
		if err := ctx.Err(); err != nil {
			return planning.Plan{}, err
		}
		names = append(names, step.action)
	}
	slices.Reverse(names)
	return planning.NewPlan(names...)
}

type searchNode struct {
	state planning.WorldState
	key   string
	path  *path
	order uint64
}

type frontier []*searchNode

func (f frontier) Len() int { return len(f) }

func (f frontier) Less(left, right int) bool {
	if f[left].path.cost != f[right].path.cost {
		return f[left].path.cost < f[right].path.cost
	}
	return f[left].order < f[right].order
}

func (f frontier) Swap(left, right int) {
	f[left], f[right] = f[right], f[left]
}

func (f *frontier) Push(value any) { *f = append(*f, value.(*searchNode)) }

func (f *frontier) Pop() any {
	old := *f
	last := len(old) - 1
	value := old[last]
	old[last] = nil
	*f = old[:last]
	return value
}

type search struct {
	problem           planning.Problem
	actions           []planning.Action
	maxExpansions     run.Quota
	maxGeneratedNodes run.Quota
	frontier          frontier
	best              map[string]*path
	nextOrder         uint64
	expansions        uint64
}

func newSearch(problem planning.Problem, maxExpansions, maxGeneratedNodes run.Quota) *search {
	s := &search{
		problem: problem, actions: problem.Actions(), maxExpansions: maxExpansions,
		maxGeneratedNodes: maxGeneratedNodes, best: make(map[string]*path),
	}
	start := problem.InitialState()
	s.push(start, start.Key(), &path{})
	return s
}

func (s *search) push(state planning.WorldState, key string, route *path) {
	s.best[key] = route
	heap.Push(&s.frontier, &searchNode{state: state, key: key, path: route, order: s.nextOrder})
	s.nextOrder++
}

func (s *search) run(ctx context.Context) (*path, error) {
	for s.frontier.Len() > 0 {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		current := heap.Pop(&s.frontier).(*searchNode)
		if current.path != s.best[current.key] {
			continue
		}
		if !s.maxExpansions.Allows(s.expansions, 1) {
			return nil, ErrExpansionLimitReached
		}
		if s.expansions == math.MaxUint64 {
			return nil, run.ErrCounterExhausted
		}
		s.expansions++
		if s.problem.Goal().SatisfiedBy(current.state) {
			return current.path, nil
		}
		if err := s.expand(ctx, current); err != nil {
			return nil, err
		}
	}
	return nil, nil
}

func (s *search) expand(ctx context.Context, current *searchNode) error {
	for _, action := range s.actions {
		if err := ctx.Err(); err != nil {
			return err
		}
		if !action.Applicable(current.state) {
			continue
		}
		nextState, err := action.Apply(current.state)
		if err != nil {
			return fmt.Errorf("goap: apply Action %q at state %q: %w", action.Name(), current.key, err)
		}
		nextKey := nextState.Key()
		if nextKey == current.key {
			continue
		}
		edgeCost, err := action.Cost(current.state)
		if err != nil {
			return fmt.Errorf("goap: Action %q at state %q: %w", action.Name(), current.key, err)
		}
		if cancelErr := ctx.Err(); cancelErr != nil {
			return cancelErr
		}
		if err := s.relax(action, current.path, nextState, nextKey, current.path.cost+edgeCost); err != nil {
			return err
		}
	}
	return nil
}

func (s *search) relax(action planning.Action, previous *path, state planning.WorldState, key string, cost float64) error {
	if math.IsInf(cost, 0) {
		return fmt.Errorf("%w: Action %q overflows cumulative cost", planning.ErrInvalidActionCost, action.Name())
	}
	if best := s.best[key]; best != nil && cost >= best.cost {
		return nil
	}
	if !s.maxGeneratedNodes.Allows(s.nextOrder, 1) {
		return ErrGenerationLimitReached
	}
	if s.nextOrder == math.MaxUint64 {
		return run.ErrCounterExhausted
	}
	s.push(state, key, &path{previous: previous, action: action.Name(), cost: cost})
	return nil
}

func (s *search) hasGoalProducers(ctx context.Context) (bool, error) {
	initial := s.problem.InitialState()
	for _, required := range s.problem.Goal().Conditions() {
		if err := ctx.Err(); err != nil {
			return false, err
		}
		if initial.Truth(required.Key()) == required.Truth() {
			continue
		}
		produced, err := s.produces(ctx, required)
		if err != nil || !produced {
			return false, err
		}
	}
	return true, ctx.Err()
}

func (s *search) produces(ctx context.Context, required planning.Condition) (bool, error) {
	for _, action := range s.actions {
		for _, effect := range action.Effects() {
			if err := ctx.Err(); err != nil {
				return false, err
			}
			if effect == required {
				return true, nil
			}
		}
	}
	return false, nil
}
