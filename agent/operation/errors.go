package operation

import "github.com/Tangerg/scope/agent/run"

var (
	ErrInvalidExecutionState = run.NewClassifiedError(
		run.FailureKindContract,
		"operation.state.invalid",
		"operation: invalid execution state",
	)
	ErrInvalidProtocol = run.NewClassifiedError(
		run.FailureKindContract,
		"operation.protocol.invalid",
		"operation: invalid execution protocol",
	)
)
