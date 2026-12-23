package operation

import "github.com/Tangerg/scope/agent/run"

var ErrInvalidProtocol = run.NewClassifiedError(
	run.FailureKindContract,
	"operation.protocol.invalid",
	"operation: invalid protocol",
)
