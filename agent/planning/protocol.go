package planning

import (
	"github.com/Tangerg/scope/agent/internal/strategy/stepfail"
	"github.com/Tangerg/scope/agent/run"
)

// declaredOperation is the payload of a dispatcher Effect: the Action it
// attempts, or no Action when it senses. The process input and the observation
// it acts on are already recorded, so they reach the dispatcher as an operand.
type declaredOperation struct {
	Action string `json:"action,omitempty"`
}

func (d declaredOperation) effect(policy run.EffectPolicy) (run.Effect, error) {
	payload, err := run.EncodePayload(d)
	if err != nil {
		return run.Effect{}, err
	}
	return run.NewDispatcherEffect(payload, policy)
}

// sensingPolicy lets sensing repeat because it is side-effect-free.
var sensingPolicy = run.EffectPolicy{Replay: run.ReplayPolicySameIdentity}

// The settlement status owns whether an operation succeeded. A successful
// sensing settlement carries the observed world state and a successful Action
// settlement carries nothing; a failed settlement carries run.Failure.
type senseResult struct {
	WorldState WorldState `json:"world_state" jsonwire:"required"`
}

type actionCompleted struct{}

// Execution records these settlement failures unchanged, so each code is the
// one name of its fact in every Log and Output.
const (
	failureCodePlanningDispatchRejected = "planning.dispatch.rejected"
	failureCodePlanningSensingFailed    = "planning.sensing.failed"
	failureCodePlanningActionFailed     = "planning.action.failed"
)

func senseSettlement(state WorldState, cause error) (run.Settlement, error) {
	if cause != nil {
		return stepfail.Settlement(run.FailureKindExternal, failureCodePlanningSensingFailed, cause.Error())
	}
	payload, err := run.EncodePayload(senseResult{WorldState: state})
	if err != nil {
		return run.Settlement{}, err
	}
	return run.NewSettlement(run.SettlementStatusSucceeded, payload)
}
