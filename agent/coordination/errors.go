package coordination

import (
	"errors"

	"github.com/Tangerg/scope/agent/run"
)

var ErrInvalidConfig = errors.New("coordination: invalid configuration")

var ErrInvalidProtocol = run.NewClassifiedError(
	run.FailureKindContract,
	"coordination.protocol.invalid",
	"coordination: invalid protocol",
)
