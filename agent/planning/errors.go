package planning

import (
	"errors"

	"github.com/Tangerg/scope/agent/run"
)

var (
	ErrInvalidOutput     = errors.New("planning: invalid output")
	ErrInvalidCondition  = errors.New("planning: invalid condition")
	ErrInvalidWorldState = errors.New("planning: invalid world state")
	ErrInvalidGoal       = errors.New("planning: invalid goal")
	ErrInvalidAction     = errors.New("planning: invalid action")
	ErrInvalidActionCost = errors.New("planning: invalid action cost")
	ErrInvalidPlan       = errors.New("planning: invalid plan")
	ErrInvalidProblem    = errors.New("planning: invalid problem")
	ErrInvalidConfig     = errors.New("planning: invalid configuration")
)

var (
	ErrInvalidExecutionState = run.NewClassifiedError(
		run.FailureKindContract,
		"planning.state.invalid",
		"planning: invalid execution state",
	)
	ErrInvalidProtocol = run.NewClassifiedError(
		run.FailureKindContract,
		"planning.protocol.invalid",
		"planning: invalid protocol",
	)
)
