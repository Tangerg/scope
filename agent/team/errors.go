package team

import (
	"errors"

	"github.com/Tangerg/scope/agent/run"
)

var ErrInvalidConfig = errors.New("team: invalid configuration")

var (
	ErrInvalidDecision = run.NewClassifiedError(
		run.FailureKindContract,
		"team.decision.invalid",
		"team: invalid decision",
	)
	ErrInvalidExecutionState = run.NewClassifiedError(
		run.FailureKindContract,
		"team.state.invalid",
		"team: invalid execution state",
	)
	ErrInvalidProtocol = run.NewClassifiedError(
		run.FailureKindContract,
		"team.protocol.invalid",
		"team: invalid protocol",
	)
	ErrTurnLimitExceeded = run.NewClassifiedError(
		run.FailureKindExecution,
		"team.turn.limit_exceeded",
		"team: turn limit exceeded",
	)
)
