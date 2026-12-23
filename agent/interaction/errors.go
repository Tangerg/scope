package interaction

import (
	"errors"

	"github.com/Tangerg/scope/agent/run"
)

var (
	ErrInvalidConfig             = errors.New("interaction: invalid configuration")
	ErrInvalidToolSet            = errors.New("interaction: invalid tool set")
	ErrInvalidDelegate           = errors.New("interaction: invalid delegate")
	ErrInvalidInput              = errors.New("interaction: invalid input")
	ErrInvalidOutput             = errors.New("interaction: invalid output")
	ErrInvalidModelSettlement    = errors.New("interaction: invalid model settlement")
	ErrInvalidToolAdvertisement  = errors.New("interaction: invalid tool advertisement")
	ErrInvalidPendingToolInput   = errors.New("interaction: invalid pending tool input")
	ErrInvalidCompletionDecision = errors.New("interaction: invalid completion decision")
)

// ErrModelResponseTooLarge reports a model response or prepared context larger
// than Config.MaxResponseBytes. A model call that returned such a response is
// Unknown.
var ErrModelResponseTooLarge = errors.New("interaction: model response exceeds byte limit")

// ErrModelStreamTooLarge reports a stream larger than
// StreamModelConfig.MaxStreamBytes. The model call is Unknown.
var ErrModelStreamTooLarge = errors.New("interaction: encoded model response deltas exceed stream byte limit")

var (
	ErrInvalidSteer = run.NewClassifiedError(
		run.FailureKindContract,
		"interaction.steer.invalid",
		"interaction: invalid steer",
	)

	ErrInvalidProtocol = run.NewClassifiedError(
		run.FailureKindContract,
		"interaction.protocol.invalid",
		"interaction: invalid protocol",
	)
	// ErrInvalidModelResponse reports a valid chat.Response the Interaction
	// cannot use.
	ErrInvalidModelResponse = run.NewClassifiedError(
		run.FailureKindExternal,
		"interaction.model.response_invalid",
		"interaction: invalid model response",
	)
)

// The classifications of the failures that end an Interaction, other than those
// of the errors above. Compare them with the Classification of the run.Failure
// in the Termination.
var (
	// FailureToolCallsNotCompleted reports a response that has tool calls but
	// finished for neither chat.FinishReasonToolCalls nor
	// chat.FinishReasonLength. None of the calls ran.
	FailureToolCallsNotCompleted = run.NewFailureClassification(run.FailureKindExternal, "interaction.model.tool_calls_not_completed")
	FailureModelFailed           = run.NewFailureClassification(run.FailureKindExternal, "interaction.model.failed")
	FailureModelNotExecuted      = run.NewFailureClassification(run.FailureKindExternal, "interaction.model.not_executed")
	// FailureContextRejected reports a definite failure of the ContextPreparer.
	FailureContextRejected = run.NewFailureClassification(run.FailureKindExternal, "interaction.context.rejected")
	// FailureDispatchRejected reports an Effect the dispatcher cannot serve,
	// such as one whose collaborator is not configured.
	FailureDispatchRejected          = run.NewFailureClassification(run.FailureKindContract, "interaction.dispatch.rejected")
	FailureToolAdvertisementInvalid  = run.NewFailureClassification(run.FailureKindContract, "interaction.tool.advertisement_invalid")
	FailureCompletionDecisionInvalid = run.NewFailureClassification(run.FailureKindContract, "interaction.completion.decision_invalid")
	FailureCompletionValidatorFailed = run.NewFailureClassification(run.FailureKindExecution, "interaction.completion.validator_failed")
	FailureContextPolicyFailed       = run.NewFailureClassification(run.FailureKindExecution, "interaction.context.policy_failed")
	FailureModelCallLimitExceeded    = run.NewFailureClassification(run.FailureKindExecution, "interaction.model.call_limit_exceeded")
	// FailureOutputTooLarge reports an Output larger than run.MaxPayloadBytes.
	FailureOutputTooLarge = run.NewFailureClassification(run.FailureKindExecution, "interaction.output.too_large")
)
