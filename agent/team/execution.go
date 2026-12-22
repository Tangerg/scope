package team

import (
	"context"
	"fmt"
	"math"

	"github.com/Tangerg/scope/agent/internal/strategy/child"
	"github.com/Tangerg/scope/agent/run"
)

var failureCoordinatorNotCompleted = run.NewFailureClassification(run.FailureKindExternal, "team.coordinator.not_completed")

type execution struct {
	definition *definition
	state      executionState
}

func (e *execution) Snapshot() (run.ExecutionState, error) {
	return run.NewExecutionState(executionStateKind, e.state)
}

func (e *execution) Step(ctx context.Context, turn run.Turn) (run.Transition, error) {
	if err := ctx.Err(); err != nil {
		return run.Transition{}, err
	}
	for _, message := range turn.Messages.All {
		if !e.state.accept(message) {
			return run.Transition{}, fmt.Errorf("%w: message answers no outstanding team operation", ErrInvalidProtocol)
		}
	}
	if e.state.Coordinator.Valid() {
		return e.followCoordinator(ctx, turn)
	}
	return e.advance(turn, nil)
}

// followCoordinator waits for the current turn's coordinator and applies its
// decision; a coordinator that ends without one ends the collaboration.
func (e *execution) followCoordinator(ctx context.Context, turn run.Turn) (run.Transition, error) {
	if !e.state.Coordinator.Done() {
		return run.Yield(turn.Messages.Len(), nil)
	}
	output, failure := e.state.Coordinator.Outcome(failureCoordinatorNotCompleted, "coordinator")
	if failure.Valid() {
		return run.Fail(turn.Messages.Len(), failure)
	}
	decision, err := output.Decode[Decision]()
	if err != nil {
		return run.Transition{}, err
	}
	return e.applyDecision(ctx, turn, decision)
}

// advance starts the next turn beside effects once nothing holds it back.
func (e *execution) advance(turn run.Turn, effects []run.Effect) (run.Transition, error) {
	progress := e.state.progress()
	if e.state.awaitsControls() || e.state.awaitsTasks(progress) {
		return run.Yield(turn.Messages.Len(), effects)
	}
	if !e.definition.maxTurns.Allows(e.state.TurnNumber, 1) {
		return run.Transition{}, ErrTurnLimitExceeded
	}
	if e.state.TurnNumber == math.MaxUint64 {
		return run.Transition{}, run.ErrCounterExhausted
	}
	effect, err := e.startTurn(turn.Process, progress.ended)
	if err != nil {
		return run.Transition{}, err
	}
	return run.Yield(turn.Messages.Len(), append(effects, effect))
}

func (e *execution) startTurn(process run.ProcessID, ended uint64) (run.Effect, error) {
	number := e.state.TurnNumber + 1
	input := Turn{Number: number, State: e.state.WorkingState, Tasks: make([]Task, len(e.state.Tasks)), Controls: e.state.Controls, Workers: make([]run.Descriptor, len(e.definition.workers))}
	for index, task := range e.state.Tasks {
		input.Tasks[index] = task.project()
	}
	for index, worker := range e.definition.workers {
		input.Workers[index] = worker.Program.Descriptor()
	}
	payload, err := run.EncodePayload(input)
	if err != nil {
		return run.Effect{}, err
	}
	key, err := turnKey(number)
	if err != nil {
		return run.Effect{}, err
	}
	spec, err := e.definition.coordinator.Spec(key, payload)
	if err != nil {
		return run.Effect{}, err
	}
	invocation, effect, err := child.Start(process, spec)
	if err != nil {
		return run.Effect{}, err
	}
	// The committed coordinator input now owns this turn's state and receipts.
	// Task history still feeds later turns and can advance during this one.
	e.state = executionState{
		TurnNumber: number, Coordinator: invocation, ReportedEnds: new(ended),
		Tasks: e.state.Tasks, positions: e.state.positions,
	}
	return effect, nil
}

func (e *execution) applyDecision(ctx context.Context, turn run.Turn, decision Decision) (run.Transition, error) {
	if err := ctx.Err(); err != nil {
		return run.Transition{}, err
	}
	if err := decision.validateShape(); err != nil {
		return run.Transition{}, err
	}
	state, err := e.definition.descriptor.AdmitInput(decision.State)
	if err != nil {
		return run.Transition{}, fmt.Errorf("%w: working state: %w", ErrInvalidDecision, err)
	}
	if decision.completes() {
		output, outputErr := e.definition.descriptor.AdmitOutput(decision.Output)
		if outputErr != nil {
			return run.Transition{}, outputErr
		}
		return run.Complete(turn.Messages.Len(), output)
	}
	if err = e.validateActions(decision); err != nil {
		return run.Transition{}, err
	}
	effects, err := e.declareActions(ctx, turn.Process, decision)
	if err != nil {
		return run.Transition{}, err
	}
	e.state.Coordinator = child.Invocation{}
	e.state.WorkingState = state
	if decision.Mode == ModeContinue {
		e.state.ReportedEnds = nil
	}
	return e.advance(turn, effects)
}

// validateActions holds the tasks and controls of a decision to the configured
// limits.
func (e *execution) validateActions(decision Decision) error {
	progress := e.state.progress()
	switch requested := uint64(len(decision.Tasks)); {
	case !e.definition.maxTasks.Allows(uint64(len(e.state.Tasks)), requested):
		return fmt.Errorf("%w: %d more tasks exceed MaxTasks", ErrInvalidDecision, requested)
	case progress.outstanding+requested > uint64(e.definition.maxConcurrentTasks):
		return fmt.Errorf("%w: %d more tasks exceed MaxConcurrentTasks", ErrInvalidDecision, requested)
	case uint64(len(decision.Controls)) > uint64(e.definition.maxControlsPerTurn):
		return fmt.Errorf("%w: %d controls exceed MaxControlsPerTurn", ErrInvalidDecision, len(decision.Controls))
	case decision.Mode == ModeWait && progress.outstanding+requested == 0 && progress.ended == *e.state.ReportedEnds:
		return fmt.Errorf("%w: no outstanding task to wait for", ErrInvalidDecision)
	default:
		return nil
	}
}

// declareActions puts controls first: they can only target tasks the
// coordinator saw, and each receipt then has the index of its control.
func (e *execution) declareActions(ctx context.Context, process run.ProcessID, decision Decision) ([]run.Effect, error) {
	state := &e.state
	effects := make([]run.Effect, 0, len(decision.Controls)+len(decision.Tasks)+1)
	controls := make([]ControlReceipt, 0, len(decision.Controls))
	for _, control := range decision.Controls {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		if _, known := state.positions[control.Task]; !known {
			return nil, fmt.Errorf("%w: control of unknown task %q", ErrInvalidDecision, control.Task)
		}
		effect, err := control.effect(process)
		if err != nil {
			return nil, err
		}
		controls = append(controls, ControlReceipt{Control: control})
		effects = append(effects, effect)
	}
	state.Controls = controls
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
		invocation, effect, err := child.Start(process, spec)
		if err != nil {
			return nil, err
		}
		state.Tasks = append(state.Tasks, taskState{Request: request, Invocation: invocation})
		effects = append(effects, effect)
	}
	return effects, nil
}
