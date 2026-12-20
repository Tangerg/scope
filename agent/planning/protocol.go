package planning

import (
	"fmt"

	"github.com/Tangerg/scope/agent/internal/jsonwire"
	"github.com/Tangerg/scope/agent/internal/strategy/stepfail"
	"github.com/Tangerg/scope/agent/run"
)

type operation string

const (
	operationSense  operation = "sense"
	operationAction operation = "action"
)

// effectEnvelope is a sense request unless it names an Action.
type effectEnvelope struct {
	Input  run.Payload `json:"input"`
	Action *actionCall `json:"action,omitzero"`
}

func (e effectEnvelope) operation() operation {
	if e.Action != nil {
		return operationAction
	}
	return operationSense
}

// actionCall names the bound Action; the binding owns its description.
type actionCall struct {
	Name       string     `json:"name"`
	WorldState WorldState `json:"world_state" jsonwire:"required"`
}

func (a *actionCall) UnmarshalJSON(data []byte) error {
	type wire actionCall
	return jsonwire.DecodeInto(data, (*wire)(a))
}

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

// newSenseEffect declares sensing, which is side-effect-free and so may repeat.
func newSenseEffect(input run.Payload) (run.Effect, error) {
	payload, err := run.EncodePayload(effectEnvelope{Input: input})
	if err != nil {
		return run.Effect{}, err
	}
	return run.NewDispatcherEffect(payload, run.EffectPolicy{Replay: run.ReplayPolicySameIdentity})
}

// newActionEffect declares a dispatcher Action the Planner selected, under the
// policy its binding declared. Its plan passed EvaluatePlan against the
// current state, so the Action applies.
func newActionEffect(input run.Payload, binding actionDeclaration, state WorldState) (run.Effect, error) {
	payload, err := run.EncodePayload(effectEnvelope{
		Input: input,
		Action: &actionCall{
			Name: binding.action.name, WorldState: state,
		},
	})
	if err != nil {
		return run.Effect{}, err
	}
	return run.NewDispatcherEffect(payload, binding.policy)
}

func decodeEffect(payload run.Payload) (effectEnvelope, error) {
	envelope, err := payload.Decode[effectEnvelope]()
	if err != nil {
		return effectEnvelope{}, fmt.Errorf("%w: decode Effect: %w", ErrInvalidProtocol, err)
	}
	if !envelope.valid() {
		return effectEnvelope{}, ErrInvalidProtocol
	}
	return envelope, nil
}

func (e effectEnvelope) valid() bool {
	if !e.Input.Valid() {
		return false
	}
	return e.Action == nil || run.QualifiedName(e.Action.Name).Valid()
}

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
