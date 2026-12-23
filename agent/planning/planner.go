package planning

import "context"

// Planner searches for a plan. It keeps the rules for Step callbacks of
// [github.com/Tangerg/scope/agent], except that Plan takes a context, which can
// stop the search.
type Planner interface {
	// Plan returns false without an error only if a complete search found no
	// plan. A search that did not complete returns an error. Equal Problems
	// have equal Plans.
	Plan(ctx context.Context, problem Problem) (plan Plan, found bool, err error)
}

type PlannerFunc func(ctx context.Context, problem Problem) (plan Plan, found bool, err error)

func (p PlannerFunc) Plan(ctx context.Context, problem Problem) (Plan, bool, error) {
	return p(ctx, problem)
}
