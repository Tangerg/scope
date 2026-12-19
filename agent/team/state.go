package team

import (
	"context"
	"fmt"

	"github.com/Tangerg/scope/agent/internal/strategy/child"
	"github.com/Tangerg/scope/agent/run"
)

const turnPrefix = "team.turn."

func turnKey(number uint64) (run.ChildKey, error) {
	return run.ParseChildKey(fmt.Sprintf("%s%d", turnPrefix, number))
}

type taskState struct {
	Request    TaskRequest      `json:"request"`
	Invocation child.Invocation `json:"invocation"`
}

func (t taskState) validate(definition *definition) error {
	worker := definition.worker(t.Request.Worker)
	if _, err := t.Request.spec(worker); err != nil {
		return err
	}
	if !t.Invocation.Valid() {
		return ErrInvalidExecutionState
	}
	if process := t.Invocation.Process(); process.Valid() {
		if key, _ := process.Key(); key != t.Request.Key {
			return ErrInvalidExecutionState
		}
	}
	output, completed := t.Invocation.Termination().Output()
	if !completed {
		return nil
	}
	return worker.Program.Descriptor().ValidateOutput(output)
}

func (t taskState) project() Task {
	task := Task{Request: t.Request}
	if process := t.Invocation.Process(); process.Valid() {
		task.Process = new(process)
	}
	if outcome := t.Invocation.Termination(); outcome.Valid() {
		task.Outcome = new(outcome)
	}
	if rejection := t.Invocation.Rejection(); rejection.Valid() {
		task.Rejection = new(rejection)
	}
	return task
}

func (t taskState) processID(parent run.ProcessID) (run.ProcessID, bool) {
	if process := t.Invocation.Process(); process.Valid() {
		owner, _ := process.Parent()
		key, _ := process.Key()
		return process, owner == parent && key == t.Request.Key
	}
	if !t.Invocation.Termination().Valid() {
		return run.ProcessID{}, false
	}
	// The task may have exited during the coordinator's turn.
	id, err := parent.Child(t.Request.Key)
	return id, err == nil
}

type controlState struct {
	Control Control         `json:"control"`
	Effect  *run.EffectID   `json:"effect,omitzero"`
	Result  *run.Settlement `json:"result,omitzero"`
}

// valid requires exactly one of a pending Effect and its definite result.
func (c controlState) valid() bool {
	if c.Control.validate() != nil || (c.Effect == nil) == (c.Result == nil) {
		return false
	}
	if c.Effect != nil {
		return c.Effect.Valid()
	}
	return c.Result.Valid() && c.Result.Status() != run.SettlementStatusUnknown
}

func (c controlState) project() ControlReceipt {
	return ControlReceipt{Control: c.Control, Result: c.Result}
}

type executionState struct {
	WorkingState   run.Payload       `json:"working_state,omitzero"`
	TurnNumber     uint64            `json:"turn_number"`
	Coordinator    *child.Invocation `json:"coordinator,omitzero"`
	Tasks          []taskState       `json:"tasks,omitempty"`
	Controls       []controlState    `json:"controls,omitempty"`
	WaitForTask    bool              `json:"wait_for_task,omitzero"`
	OutcomeArrived bool              `json:"outcome_arrived,omitzero"`
}

func (e executionState) remainingCount() int {
	count := 0
	for _, task := range e.Tasks {
		if !task.Invocation.Done() {
			count++
		}
	}
	return count
}

// nextTurnDue reports whether the coordinator runs again: every action of the
// last decision has its receipt, and a waiting decision has seen a task finish
// or has no task left to wait for.
func (e executionState) nextTurnDue() bool {
	waiting := e.WaitForTask && !e.OutcomeArrived && e.remainingCount() > 0
	return !e.unapplied() && !waiting
}

func (e executionState) unapplied() bool {
	for _, task := range e.Tasks {
		if task.Invocation.Request().Valid() {
			return true
		}
	}
	for _, control := range e.Controls {
		if control.Effect != nil {
			return true
		}
	}
	return false
}

func (e executionState) validate(ctx context.Context, definition *definition) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if e.Coordinator == nil {
		if err := definition.descriptor.ValidateInput(e.WorkingState); err != nil {
			return err
		}
	}
	if !e.withinBounds(definition) || !e.coordinatorValid() {
		return ErrInvalidExecutionState
	}
	tasks := make(map[run.ChildKey]*taskState, len(e.Tasks))
	for index := range e.Tasks {
		task := &e.Tasks[index]
		if err := ctx.Err(); err != nil {
			return err
		}
		if _, exists := tasks[task.Request.Key]; exists {
			return ErrInvalidExecutionState
		}
		if err := task.validate(definition); err != nil {
			return err
		}
		tasks[task.Request.Key] = task
	}
	for _, control := range e.Controls {
		task := tasks[control.Control.Task]
		if task == nil || !control.valid() || task.Invocation.Request().Valid() || task.Invocation.Rejection().Valid() {
			return ErrInvalidExecutionState
		}
	}
	return e.validateObligations(ctx)
}

func (e executionState) validateObligations(ctx context.Context) error {
	var claims obligationClaims
	if e.Coordinator != nil && !claims.claimInvocation(*e.Coordinator) {
		return ErrInvalidExecutionState
	}
	for index, task := range e.Tasks {
		if err := ctx.Err(); err != nil {
			return err
		}
		if !claims.claimInvocation(task.Invocation) {
			return ErrInvalidExecutionState
		}
		if request := task.Invocation.Request(); request.Valid() {
			if uint64(request.Index) > uint64(index) || !claims.claimBatchStart(uint64(index)-uint64(request.Index)) {
				return ErrInvalidExecutionState
			}
		}
	}
	for index, control := range e.Controls {
		if err := ctx.Err(); err != nil {
			return err
		}
		if control.Effect == nil {
			continue
		}
		if !claims.claimEffect(*control.Effect) || uint64(control.Effect.Index) < uint64(index) {
			return ErrInvalidExecutionState
		}
		newTasks := uint64(control.Effect.Index) - uint64(index)
		if newTasks > uint64(len(e.Tasks)) || !claims.claimBatchStart(uint64(len(e.Tasks))-newTasks) {
			return ErrInvalidExecutionState
		}
	}
	return ctx.Err()
}

func (e executionState) withinBounds(definition *definition) bool {
	return definition.maxTurns.Allows(e.TurnNumber) && definition.maxTasks.Allows(uint64(len(e.Tasks))) &&
		len(e.Controls) <= int(definition.maxControlsPerTurn) && e.remainingCount() <= int(definition.maxConcurrentTasks)
}

// coordinatorValid checks that an active coordinator belongs to the current
// turn, whose number names its child key.
func (e executionState) coordinatorValid() bool {
	if e.Coordinator == nil {
		return true
	}
	if e.WorkingState.Valid() || len(e.Controls) != 0 {
		return false
	}
	if e.TurnNumber == 0 || e.WaitForTask || e.unapplied() {
		return false
	}
	return e.Coordinator.ValidateSingle(func() (run.ChildKey, error) { return turnKey(e.TurnNumber) }) == nil
}
