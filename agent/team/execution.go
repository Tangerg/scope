package team

import (
	"context"
	"fmt"
	"math"

	"github.com/Tangerg/scope/agent/internal/strategy/child"
	"github.com/Tangerg/scope/agent/internal/strategy/stepfail"
	"github.com/Tangerg/scope/agent/run"
)

const failureCodeCoordinatorNotCompleted = "team.coordinator.not_completed"

type execution struct {
	definition *definition
	state      executionState
}

func (e *execution) Snapshot() (run.ExecutionState, error) {
	return run.NewExecutionState(stateKind, e.state)
}

func (e *execution) Step(ctx context.Context, turn run.Turn) (run.Transition, error) {
	if err := ctx.Err(); err != nil {
		return run.Transition{}, err
	}
	for _, message := range turn.Messages.All {
		if err := e.accept(message); err != nil {
			return run.Transition{}, err
		}
	}
	consumed := uint32(turn.Messages.Len())
	if e.state.Coordinator != nil {
		return e.followCoordinator(ctx, turn, consumed)
	}
	if e.state.pending() {
		return run.Yield(consumed, nil)
	}
	return e.advance(turn, consumed, e.state.progress())
}

// followCoordinator waits for the current turn's coordinator and applies its
// decision; a coordinator that ends without one ends the collaboration.
func (e *execution) followCoordinator(ctx context.Context, turn run.Turn, consumed uint32) (run.Transition, error) {
	invocation := e.state.Coordinator
	if rejection := invocation.Rejection(); rejection.Valid() {
		return run.Fail(consumed, rejection)
	}
	termination := invocation.Termination()
	if !termination.Valid() {
		return run.Yield(consumed, nil)
	}
	if failure, failed := termination.Failure(); failed {
		return run.Fail(consumed, failure)
	}
	output, completed := termination.Output()
	if !completed {
		return stepfail.Transition(consumed, run.FailureKindExternal, failureCodeCoordinatorNotCompleted, termination.Reason())
	}
	decision, err := output.Decode[Decision]()
	if err != nil {
		return run.Transition{}, err
	}
	return e.applyDecision(ctx, turn, decision, consumed)
}

func (e *execution) accept(message run.Message) error {
	state := &e.state
	target := state.Coordinator
	switch value := message.(type) {
	case run.Exit:
		key, _ := value.Child.Key()
		if index, found := state.positions[key]; found {
			target = &state.Tasks[index].Invocation
		}
	case run.Completion:
		if state.Coordinator != nil {
			break
		}
		position := uint64(state.batchStart) + uint64(value.Effect.Index)
		if position < uint64(len(state.Tasks)) {
			target = &state.Tasks[position].Invocation
		} else if index := position - uint64(len(state.Tasks)); index < uint64(len(state.Controls)) {
			control := &state.Controls[index]
			if control.Effect != nil && *control.Effect == value.Effect {
				*control = controlState{Control: control.Control, Result: new(value.Outcome)}
				return nil
			}
		}
	}
	if target != nil {
		if matched, err := target.Accept(message); matched || err != nil {
			return err
		}
	}
	return fmt.Errorf("%w: message answers no outstanding team operation", ErrInvalidProtocol)
}

func (e *execution) advance(turn run.Turn, consumed uint32, progress taskProgress) (run.Transition, error) {
	if e.state.waiting(progress) {
		return run.Yield(consumed, nil)
	}
	return e.startTurn(turn, consumed, progress.exits)
}

func (e *execution) startTurn(runtimeTurn run.Turn, consumed uint32, exits uint64) (run.Transition, error) {
	if !e.definition.maxTurns.Allows(e.state.TurnNumber, 1) {
		return run.Transition{}, ErrTurnLimit
	}
	if e.state.TurnNumber == math.MaxUint64 {
		return run.Transition{}, run.ErrCounterExhausted
	}
	number := e.state.TurnNumber + 1
	input := Turn{Number: number, State: e.state.WorkingState, Tasks: make([]Task, len(e.state.Tasks)), Controls: make([]ControlReceipt, len(e.state.Controls)), Workers: make([]run.Descriptor, len(e.definition.workers))}
	for index, task := range e.state.Tasks {
		input.Tasks[index] = task.project()
	}
	for index, control := range e.state.Controls {
		input.Controls[index] = control.project()
	}
	for index, worker := range e.definition.workers {
		input.Workers[index] = worker.Program.Descriptor()
	}
	payload, err := run.EncodePayload(input)
	if err != nil {
		return run.Transition{}, err
	}
	key, err := turnKey(number)
	if err != nil {
		return run.Transition{}, err
	}
	spec, err := e.definition.coordinator.Spec(key, payload)
	if err != nil {
		return run.Transition{}, err
	}
	invocation, effect, err := child.Start(runtimeTurn.EffectID(0), spec)
	if err != nil {
		return run.Transition{}, err
	}
	// The committed coordinator input now owns this turn's state and receipts.
	// Task history still feeds later turns and can advance during this one.
	e.state = executionState{
		TurnNumber: number, Coordinator: &invocation, ReportedExits: new(exits),
		Tasks: e.state.Tasks, positions: e.state.positions,
	}
	return run.Yield(consumed, []run.Effect{effect})
}

func (e *execution) applyDecision(ctx context.Context, turn run.Turn, decision Decision, consumed uint32) (run.Transition, error) {
	if err := ctx.Err(); err != nil {
		return run.Transition{}, err
	}
	if err := decision.validateShape(); err != nil {
		return run.Transition{}, err
	}
	def := e.definition
	state, err := def.descriptor.AdmitInput(decision.State)
	if err != nil {
		return run.Transition{}, fmt.Errorf("%w: working state: %w", ErrInvalidDecision, err)
	}
	if decision.completes() {
		output, outputErr := def.descriptor.AdmitOutput(decision.Output)
		if outputErr != nil {
			return run.Transition{}, outputErr
		}
		return run.Complete(consumed, output)
	}
	progress := e.state.progress()
	if !def.maxTasks.Allows(uint64(len(e.state.Tasks)), uint64(len(decision.Tasks))) ||
		progress.outstanding+uint64(len(decision.Tasks)) > uint64(def.maxConcurrentTasks) ||
		uint64(len(decision.Controls)) > uint64(def.maxControlsPerTurn) {
		return run.Transition{}, ErrInvalidDecision
	}
	if decision.Mode == ModeWait && progress.outstanding == 0 && len(decision.Tasks) == 0 && progress.exits == *e.state.ReportedExits {
		return run.Transition{}, fmt.Errorf("%w: wait has no outstanding tasks", ErrInvalidDecision)
	}
	effects, err := e.declareActions(ctx, turn, decision)
	if err != nil {
		return run.Transition{}, err
	}
	e.state.Coordinator = nil
	e.state.WorkingState = state
	if decision.Mode == ModeContinue {
		e.state.ReportedExits = nil
	}
	if len(effects) != 0 {
		return run.Yield(consumed, effects)
	}
	return e.advance(turn, consumed, progress)
}

func (e *execution) declareActions(ctx context.Context, turn run.Turn, decision Decision) ([]run.Effect, error) {
	state := &e.state
	state.batchStart, state.nextReceipt = len(state.Tasks), len(state.Tasks)
	effects := make([]run.Effect, 0, len(decision.Tasks)+len(decision.Controls))
	for _, request := range decision.Tasks {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		if !state.indexTask(request.Key, len(state.Tasks)) {
			return nil, fmt.Errorf("%w: reused task key %q", ErrInvalidDecision, request.Key)
		}
		spec, err := request.spec(e.definition.worker(request.Worker))
		if err != nil {
			return nil, err
		}
		invocation, effect, err := child.Start(turn.NextEffectID(effects), spec)
		if err != nil {
			return nil, err
		}
		state.Tasks = append(state.Tasks, taskState{Request: request, Invocation: invocation})
		effects = append(effects, effect)
	}
	controls := make([]controlState, 0, len(decision.Controls))
	for _, control := range decision.Controls {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		target, found := state.controlTarget(control.Task)
		if !found {
			return nil, ErrInvalidDecision
		}
		effect, err := control.effect(turn.Process, target)
		if err != nil {
			return nil, err
		}
		controls = append(controls, controlState{Control: control, Effect: new(turn.NextEffectID(effects))})
		effects = append(effects, effect)
	}
	state.Controls = controls
	return effects, nil
}
