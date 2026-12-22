package coordination

import (
	"errors"

	"github.com/Tangerg/scope/agent/run"
)

var ErrInvalidConfig = errors.New("coordination: invalid configuration")

var (
	ErrInvalidExecutionState = run.NewClassifiedError(
		run.FailureKindContract,
		"coordination.state.invalid",
		"coordination: invalid execution state",
	)
	ErrInvalidProtocol = run.NewClassifiedError(
		run.FailureKindContract,
		"coordination.protocol.invalid",
		"coordination: invalid protocol",
	)
)
