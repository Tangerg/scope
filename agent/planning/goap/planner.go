package goap

import (
	"context"
	"errors"

	"github.com/Tangerg/scope/agent/planning"
	"github.com/Tangerg/scope/agent/run"
)

var ErrExpansionLimitExceeded = errors.New("goap: expansion limit exceeded")

var ErrGeneratedNodeLimitExceeded = errors.New("goap: generated node limit exceeded")

type Config struct {
	// MaxExpansions bounds the nodes a search expands. A search over the limit
	// returns ErrExpansionLimitExceeded. The zero value is unlimited.
	MaxExpansions run.Quota

	// MaxGeneratedNodes bounds the nodes a search adds to its frontier,
	// including the initial one and cheaper paths to a known state. A search
	// over the limit returns ErrGeneratedNodeLimitExceeded. The zero value is
	// unlimited.
	MaxGeneratedNodes run.Quota
}

// Planner is safe for concurrent use.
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
