package workflow

import (
	"errors"

	"github.com/Tangerg/scope/agent/run"
)

// Construction sentinels reject caller data before execution and therefore
// carry no Failure classification.
var (
	ErrInvalidStage = errors.New("workflow: invalid stage")

	ErrInvalidConfig = errors.New("workflow: invalid configuration")
)

// Execution sentinels own the Failure persisted when they reach Step. Wrapping
// one is the only way a Step error acquires its classification.
var (
	ErrInvalidExecutionState = run.NewClassifiedError(
		run.FailureKindContract,
		"workflow.state.invalid",
		"workflow: invalid execution state",
	)
	ErrInvalidProtocol = run.NewClassifiedError(
		run.FailureKindContract,
		"workflow.protocol.invalid",
		"workflow: invalid protocol payload",
	)

	// ErrUnknownBranch reports a SwitchSelector that named no declared Branch.
	ErrUnknownBranch = run.NewClassifiedError(
		run.FailureKindContract,
		"workflow.switch.branch_unknown",
		"workflow: selected branch is not declared",
	)

	// ErrMaxItemsExceeded reports a Map input longer than its MaxItems.
	ErrMaxItemsExceeded = run.NewClassifiedError(
		run.FailureKindContract,
		"workflow.map.max_items_exceeded",
		"workflow: map input exceeds its maximum items",
	)
)
