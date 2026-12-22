package planning

import (
	"context"
	"errors"
	"fmt"

	"github.com/Tangerg/scope/agent/internal/strategy/child"
	"github.com/Tangerg/scope/agent/run"
)

type execution struct {
	definition *definition
	input      run.Payload
	state      executionState
}

func (e *execution) Step(ctx context.Context, turn run.Turn) (run.Transition, error) {
	if err := ctx.Err(); err != nil {
		return run.Transition{}, err
	}
	if !e.state.Child.Valid() {
		if turn.Messages.Len() != 0 {
			return run.Transition{}, fmt.Errorf("%w: initial sensing does not accept Signals", ErrInvalidProtocol)
		}
		return e.sense(turn, 0, "")
	}
	consumed, err := e.state.Child.Advance(turn.Messages, ErrInvalidProtocol)
	if err != nil {
		return run.Transition{}, err
	}
	if !e.state.Child.Done() {
		return run.Yield(consumed, nil)
	}
	if e.state.Sensing {
		return e.acceptObservation(ctx, turn, consumed)
	}
	return e.acceptAction(turn, consumed)
}

func (e *execution) Snapshot() (run.ExecutionState, error) {
	return e.state.snapshot()
}

// sense observes the world, confirming the named completed Action when
// confirms is not empty.
func (e *execution) sense(turn run.Turn, consumed uint32, confirms string) (run.Transition, error) {
	e.state.Action, e.state.Sensing = confirms, true
	return e.start(turn, consumed, e.definition.sensor, e.input)
}

func (e *execution) start(turn run.Turn, consumed uint32, binding run.ChildBinding, input run.Payload) (run.Transition, error) {
	key, err := e.state.childKey()
	if err != nil {
		return run.Transition{}, err
	}
	// The key and binding were checked at construction, so Spec can only reject
	// the input: absent, or outside the child's input schema.
	spec, err := binding.Spec(key, input)
	if err != nil {
		return run.Fail(consumed, failureChildInputInvalid.Failure(err.Error()))
	}
	invocation, effect, err := child.Start(turn.Process, spec)
	if err != nil {
		return run.Transition{}, err
	}
	e.state.Child = invocation
	return run.Yield(consumed, []run.Effect{effect})
}

func (e *execution) acceptObservation(ctx context.Context, turn run.Turn, consumed uint32) (run.Transition, error) {
	output, failure := e.state.Child.Outcome(failureSensorNotCompleted, "Sensor")
	if failure.Valid() {
		return run.Fail(consumed, failure)
	}
	observed, err := output.Decode[WorldState]()
	if err != nil {
		return run.Transition{}, fmt.Errorf("%w: observation: %w", ErrInvalidProtocol, err)
	}
	e.state.WorldState = observed
	if e.state.Action != "" {
		// Restore and acceptAction only record a bound Action here.
		binding, _ := e.definition.action(e.state.Action)
		status := AttemptSucceeded
		if !observed.Satisfies(binding.Action.effects...) {
			status = AttemptUnconfirmed
		}
		e.state.recordAttempt(Attempt{ActionName: run.QualifiedName(e.state.Action), Status: status})
	}
	return e.decide(ctx, turn, consumed)
}

// acceptAction observes the world after an Action. A completed one stays
// unconfirmed until that observation; a failed one is already an attempt.
func (e *execution) acceptAction(turn run.Turn, consumed uint32) (run.Transition, error) {
	_, failure := e.state.Child.Outcome(failureActionNotCompleted, "Action")
	if !failure.Valid() {
		return e.sense(turn, consumed, e.state.Action)
	}
	e.state.recordAttempt(Attempt{ActionName: run.QualifiedName(e.state.Action), Status: AttemptFailed, Diagnostic: run.NormalizeDiagnostic(failure.String())})
	return e.sense(turn, consumed, "")
}

func (e *execution) problem() Problem {
	actions := make([]Action, 0, len(e.definition.actions)-len(e.state.excluded))
	for _, binding := range e.definition.actions {
		if !e.state.excluded[binding.Action.name] {
			actions = append(actions, binding.Action)
		}
	}
	return Problem{initial: e.state.WorldState, goal: e.definition.goal, actions: actions}
}

func (e *execution) decide(ctx context.Context, turn run.Turn, consumed uint32) (run.Transition, error) {
	if outcome, stop := e.state.beforePlanning(e.definition); stop {
		return e.complete(consumed, outcome)
	}
	problem := e.problem()
	plan, found, err := e.definition.planner.Plan(ctx, problem)
	if cancelErr := ctx.Err(); cancelErr != nil {
		return run.Transition{}, cancelErr
	}
	if err != nil {
		return e.failPlanning(consumed, failurePlannerFailed, err)
	}
	if !found {
		if len(e.state.Attempts) == 0 {
			return e.complete(consumed, OutcomeUnreachable)
		}
		return e.complete(consumed, OutcomeStuck)
	}
	if _, err := problem.EvaluatePlan(ctx, plan); err != nil {
		return e.failPlanning(consumed, failurePlannerContract, err)
	}
	// EvaluatePlan admitted the plan against this definition's Actions.
	binding, _ := e.definition.action(plan.actions[0])
	return e.act(turn, consumed, binding)
}

func (e *execution) act(turn run.Turn, consumed uint32, binding ActionBinding) (run.Transition, error) {
	input := e.input
	if binding.Input != nil {
		var err error
		if input, err = binding.Input(e.input, e.state.WorldState); err != nil {
			return run.Fail(consumed, failureChildInputFailed.Failure(err.Error()))
		}
	}
	e.state.Action, e.state.Sensing = binding.Action.name, false
	return e.start(turn, consumed, binding.Child, input)
}

// failPlanning keeps cancellation a Step error rather than a Planner Failure.
func (e *execution) failPlanning(consumed uint32, classification run.FailureClassification, err error) (run.Transition, error) {
	if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
		return run.Transition{}, err
	}
	return run.Fail(consumed, classification.Failure(err.Error()))
}

func (e *execution) complete(consumed uint32, outcome Outcome) (run.Transition, error) {
	erased, err := run.EncodePayload(Output{Outcome: outcome, WorldState: e.state.WorldState, Attempts: e.state.Attempts})
	if err != nil {
		return run.Transition{}, err
	}
	return run.Complete(consumed, erased)
}

var (
	failureActionNotCompleted = run.NewFailureClassification(run.FailureKindExternal, "planning.action.not_completed")
	failureChildInputFailed   = run.NewFailureClassification(run.FailureKindContract, "planning.child.input.failed")
	failureChildInputInvalid  = run.NewFailureClassification(run.FailureKindContract, "planning.child.input.invalid")
	failurePlannerContract    = run.NewFailureClassification(run.FailureKindContract, "planning.planner.contract")
	failurePlannerFailed      = run.NewFailureClassification(run.FailureKindExecution, "planning.planner.failed")
	failureSensorNotCompleted = run.NewFailureClassification(run.FailureKindExternal, "planning.sensor.not_completed")
)
