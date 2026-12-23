package workflow

import (
	"errors"

	"github.com/Tangerg/scope/agent/run"
)

var (
	ErrInvalidConfig = errors.New("workflow: invalid configuration")
	ErrInvalidStage  = errors.New("workflow: invalid stage")
)

var (
	ErrInvalidProtocol = run.NewClassifiedError(
		run.FailureKindContract,
		"workflow.protocol.invalid",
		"workflow: invalid protocol",
	)

	// ErrUnknownBranch reports a SwitchSelector that returned the ID of no
	// Branch.
	ErrUnknownBranch = run.NewClassifiedError(
		run.FailureKindContract,
		"workflow.switch.branch_unknown",
		"workflow: selected branch is not declared",
	)

	// ErrItemLimitExceeded reports a Map input longer than MaxItems.
	ErrItemLimitExceeded = run.NewClassifiedError(
		run.FailureKindContract,
		"workflow.map.item_limit_exceeded",
		"workflow: map item limit exceeded",
	)
)
