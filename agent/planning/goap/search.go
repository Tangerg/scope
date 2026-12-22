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

// A node is one route to a state. Nodes outlive the frontier, so each holds the
// packed state and never a WorldState.
type node struct {
	previous   *node
	transition *transition
	state      string
	cost       float64
	order      uint64
}

func (n *node) plan(ctx context.Context) (planning.Plan, error) {
	var names []string
	for step := n; step.previous != nil; step = step.previous {
		if err := ctx.Err(); err != nil {
			return planning.Plan{}, err
		}
		names = append(names, step.transition.action.Name())
	}
	slices.Reverse(names)
	return planning.NewPlan(names...)
}

type frontier []*node

func (f frontier) Len() int { return len(f) }

func (f frontier) Less(left, right int) bool {
	if f[left].cost != f[right].cost {
		return f[left].cost < f[right].cost
	}
	return f[left].order < f[right].order
}

func (f frontier) Swap(left, right int) {
	f[left], f[right] = f[right], f[left]
}

func (f *frontier) Push(value any) { *f = append(*f, value.(*node)) }

func (f *frontier) Pop() any {
	old := *f
	last := len(old) - 1
	value := old[last]
	old[last] = nil
	*f = old[:last]
	return value
}

type search struct {
	space             searchSpace
	maxExpansions     run.Quota
	maxGeneratedNodes run.Quota
	frontier          frontier
	best              map[string]*node
	successor         []byte
	nextOrder         uint64
	expansions        uint64
}

func newSearch(space searchSpace, maxExpansions, maxGeneratedNodes run.Quota) *search {
	s := &search{
		space: space, maxExpansions: maxExpansions,
		maxGeneratedNodes: maxGeneratedNodes, best: make(map[string]*node),
	}
	s.push(&node{state: space.start()})
	return s
}

func (s *search) push(route *node) {
	route.order = s.nextOrder
	s.nextOrder++
	s.best[route.state] = route
	heap.Push(&s.frontier, route)
}

func (s *search) run(ctx context.Context) (*node, error) {
	for s.frontier.Len() > 0 {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		current := heap.Pop(&s.frontier).(*node)
		if current != s.best[current.state] {
			continue
		}
		if !s.maxExpansions.Allows(s.expansions, 1) {
			return nil, ErrExpansionLimitReached
		}
		s.expansions++
		if holds(current.state, s.space.goal) {
			return current, nil
		}
		if err := s.expand(ctx, current); err != nil {
			return nil, err
		}
	}
	return nil, nil
}

func (s *search) expand(ctx context.Context, current *node) error {
	source, err := s.space.world(current.state)
	if err != nil {
		return err
	}
	for index := range s.space.transitions {
		transition := &s.space.transitions[index]
		if !transition.advances(current.state) {
			continue
		}
		edgeCost, costErr := transition.action.Cost(source)
		if costErr != nil {
			return fmt.Errorf("goap: Action %q at state %q: %w", transition.action.Name(), source.Key(), costErr)
		}
		if cancelErr := ctx.Err(); cancelErr != nil {
			return cancelErr
		}
		if relaxErr := s.relax(current, transition, edgeCost); relaxErr != nil {
			return relaxErr
		}
	}
	return nil
}

func (s *search) relax(previous *node, transition *transition, edgeCost float64) error {
	cost := previous.cost + edgeCost
	if math.IsInf(cost, 0) {
		return fmt.Errorf("%w: Action %q overflows cumulative cost", planning.ErrInvalidActionCost, transition.action.Name())
	}
	s.successor = append(s.successor[:0], previous.state...)
	for _, effect := range transition.effects {
		s.successor[effect.variable] = effect.truth
	}
	if best := s.best[string(s.successor)]; best != nil && cost >= best.cost {
		return nil
	}
	if !s.maxGeneratedNodes.Allows(s.nextOrder, 1) {
		return ErrGenerationLimitReached
	}
	s.push(&node{previous: previous, transition: transition, state: string(s.successor), cost: cost})
	return nil
}
