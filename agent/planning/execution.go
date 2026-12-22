package planning

import (
	"context"
	"errors"
	"fmt"
	"strconv"

	"github.com/Tangerg/scope/agent/internal/strategy/awaited"
	"github.com/Tangerg/scope/agent/internal/strategy/child"
	"github.com/Tangerg/scope/agent/internal/strategy/stepfail"
	"github.com/Tangerg/scope/agent/run"
)

const actionChildKeyNamespace = "planning.action"

type execution struct {
	definition *definition
	input      run.Payload
	state      executionState
}

func (e *execution) Step(ctx context.Context, turn run.Turn) (run.Transition, error) {
	if err := ctx.Err(); err != nil {
		return run.Transition{}, err
	}
	switch {
	case e.state.Sense != nil:
		return e.acceptSense(ctx, turn)
	case e.state.Action != nil && e.state.Action.Child != nil:
		return e.advanceChild(turn)
	case e.state.Action != nil:
		return e.acceptAction(turn)
	case turn.Messages.Len() != 0:
		return run.Transition{}, fmt.Errorf("%w: initial sensing does not accept Signals", ErrInvalidProtocol)
	default:
		return e.requestSense(turn, 0, "")
	}
}

func (e *execution) Snapshot() (run.ExecutionState, error) {
	return e.state.snapshot()
}

// Operand hands the dispatcher the request that the awaited operation stands
// for. The state keeps the observation unchanged until the operation settles.
func (e *execution) Operand(effect run.EffectID) any {
	switch {
	case e.state.Sense != nil && e.state.Sense.effect == effect:
		return SenseRequest{EffectID: effect, Input: e.input}
	case e.state.Action != nil && e.state.Action.effect == effect:
		binding, _ := e.definition.binding(e.state.Action.Name)
		return ActionRequest{
			EffectID: effect, Input: e.input, ActionName: binding.action.name,
			ActionDescription: binding.action.description, WorldState: e.state.WorldState,
		}
	default:
		return nil
	}
}

// requestSense observes the world, confirming the named completed Action when
// confirms is not empty.
func (e *execution) requestSense(turn run.Turn, consumedMessages uint32, confirms string) (run.Transition, error) {
	effect, err := declaredOperation{}.effect(sensingPolicy)
	if err != nil {
		return run.Transition{}, err
	}
	e.state.Action = nil
	e.state.Sense = &awaitedSense{effect: turn.EffectID(0), Confirms: confirms}
	return run.Yield(consumedMessages, []run.Effect{effect})
}

func (e *execution) acceptSense(ctx context.Context, turn run.Turn) (run.Transition, error) {
	sensed, failure, err := awaited.Settlement[senseResult](e.state.Sense.effect, turn.Messages, ErrInvalidProtocol)
	if err != nil {
		return run.Transition{}, err
	}
	if failure != nil {
		return run.Fail(1, *failure)
	}
	e.state.WorldState = sensed.WorldState
	if confirms := e.state.Sense.Confirms; confirms != "" {
		// Restore and requestSense only record a bound Action here.
		binding, _ := e.definition.binding(confirms)
		e.confirmAction(binding.action)
	}
	e.state.Sense = nil
	return e.decide(ctx, turn, 1)
}

func (e *execution) confirmAction(action Action) {
	status := AttemptSucceeded
	if !e.state.WorldState.Satisfies(action.effects...) {
		status = AttemptUnconfirmed
	}
	e.state.recordAttempt(Attempt{ActionName: run.QualifiedName(action.name), Status: status})
}

func (e *execution) problem() Problem {
	actions := make([]Action, 0, len(e.definition.bindings)-len(e.state.excluded))
	for _, binding := range e.definition.bindings {
		if !e.state.excluded[binding.action.name] {
			actions = append(actions, binding.action)
		}
	}
	return Problem{initial: e.state.WorldState, goal: e.definition.goal, actions: actions}
}

func (e *execution) decide(ctx context.Context, turn run.Turn, consumedMessages uint32) (run.Transition, error) {
	if outcome, stop := e.state.beforePlanning(e.definition); stop {
		return e.complete(consumedMessages, outcome)
	}
	problem := e.problem()
	plan, found, err := e.definition.planner.Plan(ctx, problem)
	if cancelErr := ctx.Err(); cancelErr != nil {
		return run.Transition{}, cancelErr
	}
	if err != nil {
		return e.failPlanning(consumedMessages, run.FailureKindExecution, failureCodePlanningPlannerFailed, err)
	}
	if !found {
		if len(e.state.Attempts) == 0 {
			return e.complete(consumedMessages, OutcomeUnreachable)
		}
		return e.complete(consumedMessages, OutcomeStuck)
	}
	if _, err := problem.EvaluatePlan(ctx, plan); err != nil {
		return e.failPlanning(consumedMessages, run.FailureKindContract, failureCodePlanningPlannerContract, err)
	}
	// EvaluatePlan admitted the plan against this definition's Actions.
	binding, _ := e.definition.binding(plan.actions[0])
	return e.startAction(turn, consumedMessages, binding)
}

// failPlanning keeps cancellation a Step error rather than a Planner Failure.
func (e *execution) failPlanning(consumedMessages uint32, kind run.FailureKind, code string, err error) (run.Transition, error) {
	if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
		return run.Transition{}, err
	}
	return stepfail.Transition(consumedMessages, kind, code, err.Error())
}

func (e *execution) startAction(turn run.Turn, consumedMessages uint32, binding actionDeclaration) (run.Transition, error) {
	if binding.delegatesToChild() {
		return e.startChild(turn, consumedMessages, binding)
	}
	effect, err := declaredOperation{Action: binding.action.name}.effect(binding.policy)
	if err != nil {
		return run.Transition{}, err
	}
	e.state.Action = &awaitedAction{effect: turn.EffectID(0), Name: binding.action.name}
	return run.Yield(consumedMessages, []run.Effect{effect})
}

func (e *execution) startChild(turn run.Turn, consumedMessages uint32, binding actionDeclaration) (run.Transition, error) {
	childInput := e.input
	if binding.childInput != nil {
		var err error
		childInput, err = binding.childInput(e.input, e.state.WorldState)
		if err != nil {
			return stepfail.Transition(consumedMessages, run.FailureKindContract, failureCodePlanningChildInputFailed, err.Error())
		}
	}
	key, err := planningChildKey(binding.action.name, uint64(len(e.state.Attempts))+1)
	if err != nil {
		return run.Transition{}, err
	}
	// The key and binding were checked at construction, so Spec can only reject
	// the input: absent, or outside the child's input schema.
	spec, err := binding.child.Spec(key, childInput)
	if err != nil {
		return stepfail.Transition(consumedMessages, run.FailureKindContract, failureCodePlanningChildInputInvalid, err.Error())
	}
	invocation, effect, err := child.Start(turn.EffectID(0), spec)
	if err != nil {
		return run.Transition{}, err
	}
	e.state.Action = &awaitedAction{Name: binding.action.name, Child: &invocation}
	return run.Yield(consumedMessages, []run.Effect{effect})
}

func (e *execution) acceptAction(turn run.Turn) (run.Transition, error) {
	_, failure, err := awaited.Settlement[actionCompleted](e.state.Action.effect, turn.Messages, ErrInvalidProtocol)
	if err != nil {
		return run.Transition{}, err
	}
	// A contract rejection proves the Action never ran, so it ends Planning
	// instead of becoming an attempt against the world.
	if failure != nil && failure.Kind() == run.FailureKindContract {
		return run.Fail(1, *failure)
	}
	return e.finishAction(turn, 1, failure)
}

// finishAction observes the world after an Action. A succeeded one stays
// unconfirmed until that observation; a failed one is already an attempt.
func (e *execution) finishAction(turn run.Turn, consumedMessages uint32, failure *run.Failure) (run.Transition, error) {
	name := e.state.Action.Name
	if failure == nil {
		return e.requestSense(turn, consumedMessages, name)
	}
	e.state.recordAttempt(Attempt{ActionName: run.QualifiedName(name), Status: AttemptFailed, Diagnostic: run.NormalizeDiagnostic(failure.String())})
	return e.requestSense(turn, consumedMessages, "")
}

func (e *execution) advanceChild(turn run.Turn) (run.Transition, error) {
	invocation := e.state.Action.Child
	consumed, err := invocation.Advance(turn.Messages, ErrInvalidProtocol)
	if err != nil {
		return run.Transition{}, err
	}
	if !invocation.Done() {
		return run.Yield(consumed, nil)
	}
	_, failure, err := invocation.Outcome(failureCodePlanningChildNotCompleted, "child")
	if err != nil {
		return run.Transition{}, err
	}
	return e.finishAction(turn, consumed, failure)
}

func (e *execution) complete(consumedMessages uint32, outcome Outcome) (run.Transition, error) {
	erased, err := run.EncodePayload(Output{Outcome: outcome, WorldState: e.state.WorldState, Attempts: e.state.Attempts})
	if err != nil {
		return run.Transition{}, err
	}
	return run.Complete(consumedMessages, erased)
}

func planningChildKey(action string, attempt uint64) (run.ChildKey, error) {
	return run.DeriveChildKey(actionChildKeyNamespace, action, strconv.FormatUint(attempt, 10))
}

const (
	failureCodePlanningChildInputFailed  = "planning.child.input.failed"
	failureCodePlanningChildInputInvalid = "planning.child.input.invalid"
	failureCodePlanningChildNotCompleted = "planning.child.not_completed"
	failureCodePlanningPlannerContract   = "planning.planner.contract"
	failureCodePlanningPlannerFailed     = "planning.planner.failed"
)
