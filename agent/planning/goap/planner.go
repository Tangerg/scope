package goap

import (
	"context"
	"errors"

	"github.com/Tangerg/scope/agent/planning"
	"github.com/Tangerg/scope/agent/run"
)

// ErrExpansionLimitExceeded distinguishes a bounded search from an unsatisfiable Goal.
var ErrExpansionLimitExceeded = errors.New("goap: expansion limit exceeded")

// ErrGeneratedNodeLimitExceeded stops a search that generated MaxGeneratedNodes nodes.
var ErrGeneratedNodeLimitExceeded = errors.New("goap: generated node limit exceeded")

type Config struct {
	// MaxExpansions bounds non-stale nodes removed from the frontier.
	// Its zero value is unlimited. A finite zero permits an already satisfied
	// Goal but rejects search with ErrExpansionLimitExceeded.
	MaxExpansions run.Quota

	// MaxGeneratedNodes bounds cumulative frontier insertions, including the
	// initial node and cheaper replacements of discovered states. Its zero value
	// is unlimited; a finite zero rejects search with ErrGeneratedNodeLimitExceeded.
	// Already satisfied Goals need no search. This bounds entries, not byte size.
	MaxGeneratedNodes run.Quota
}

// Planner performs stateless uniform-cost search and is safe for concurrent
// use after construction.
type Planner struct{ config Config }

func New(config Config) *Planner { return &Planner{config: config} }

func (p *Planner) Plan(ctx context.Context, problem planning.Problem) (planning.Plan, bool, error) {
	if !problem.Valid() {
		return planning.Plan{}, false, planning.ErrInvalidProblem
	}
	if err := ctx.Err(); err != nil {
		return planning.Plan{}, false, err
	}
	if problem.Goal().SatisfiedBy(problem.InitialState()) {
		return planning.Plan{}, true, nil
	}
	if !p.config.MaxGeneratedNodes.Allows(1) {
		return planning.Plan{}, false, ErrGeneratedNodeLimitExceeded
	}
	space, reachable, err := newSearchSpace(ctx, problem)
	if err != nil || !reachable {
		return planning.Plan{}, false, err
	}
	goal, err := newSearch(space, p.config).run(ctx)
	if err != nil || goal == nil {
		return planning.Plan{}, false, err
	}
	plan, err := goal.plan(ctx)
	if err != nil {
		return planning.Plan{}, false, err
	}
	return plan, true, nil
}

var _ planning.Planner = (*Planner)(nil)
