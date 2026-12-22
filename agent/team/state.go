package team

import (
	"context"
	"fmt"
	"slices"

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
	output, completed := t.Invocation.Termination().Output()
	if !completed {
		return nil
	}
	_, err := worker.Program.Descriptor().AdmitOutput(output)
	return err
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

type executionState struct {
	WorkingState run.Payload       `json:"working_state,omitzero"`
	TurnNumber   uint64            `json:"turn_number"`
	Coordinator  *child.Invocation `json:"coordinator,omitzero"`
	Tasks        []taskState       `json:"tasks,omitempty"`
	Controls     []ControlReceipt  `json:"controls,omitempty"`

	// ReportedEnds counts the ended tasks the latest coordinator input showed.
	// A continuing decision releases it as soon as it stops depending on it.
	ReportedEnds *uint64 `json:"reported_ends,omitzero"`

	// Task order is append-only. Indexes are projections, rebuilt
	// from the declarations on restore and never part of a snapshot.
	positions map[run.ChildKey]int
}

// accept applies a message to the one operation it answers. Controls are the
// only Effects a decision declares besides child starts, and they come first.
func (e *executionState) accept(message run.Message) bool {
	target := e.Coordinator
	var answered run.ProcessID
	switch value := message.(type) {
	case run.Completion:
		if uint64(value.Effect.Index) >= uint64(len(e.Controls)) || e.Controls[value.Effect.Index].Result != nil {
			return false
		}
		e.Controls[value.Effect.Index].Result = new(value.Outcome)
		return true
	case run.Exit:
		answered = value.Child
	case run.Rejection:
		answered = value.Child
	}
	key, _ := answered.Key()
	if index, found := e.positions[key]; found {
		target = &e.Tasks[index].Invocation
	}
	return target != nil && target.Accept(message)
}

func (e *executionState) indexTask(key run.ChildKey, position int) bool {
	if _, used := e.positions[key]; used {
		return false
	}
	if e.positions == nil {
		e.positions = make(map[run.ChildKey]int, len(e.Tasks))
	}
	e.positions[key] = position
	return true
}

type taskProgress struct {
	outstanding uint64
	ended       uint64
}

func (e executionState) progress() taskProgress {
	var progress taskProgress
	for index := range e.Tasks {
		if e.Tasks[index].Invocation.Done() {
			progress.ended++
		} else {
			progress.outstanding++
		}
	}
	return progress
}

func (e executionState) awaitsTasks(progress taskProgress) bool {
	return e.ReportedEnds != nil && progress.ended == *e.ReportedEnds && progress.outstanding != 0
}

func (e executionState) awaitsControls() bool {
	return slices.ContainsFunc(e.Controls, func(receipt ControlReceipt) bool { return receipt.Result == nil })
}

func (e *executionState) restore(ctx context.Context, definition *definition, point run.RestorePoint) error {
	if e.TurnNumber == 0 || !definition.maxTurns.Allows(e.TurnNumber) || !definition.maxTasks.Allows(uint64(len(e.Tasks))) ||
		uint64(len(e.Controls)) > uint64(definition.maxControlsPerTurn) {
		return ErrInvalidExecutionState
	}
	if err := e.restoreTasks(ctx, definition, point.Process()); err != nil {
		return err
	}
	progress := e.progress()
	if progress.outstanding > uint64(definition.maxConcurrentTasks) || e.ReportedEnds != nil && *e.ReportedEnds > progress.ended {
		return ErrInvalidExecutionState
	}
	if e.Coordinator != nil {
		return e.restoreCoordinator(point)
	}
	checked, err := definition.descriptor.AdmitInput(e.WorkingState)
	if err != nil {
		return fmt.Errorf("%w: working state: %w", ErrInvalidExecutionState, err)
	}
	e.WorkingState = checked
	if err := e.restoreControls(ctx, point); err != nil {
		return err
	}
	if !e.awaitsControls() && !e.awaitsTasks(progress) {
		return ErrInvalidExecutionState
	}
	return nil
}

func (e *executionState) restoreTasks(ctx context.Context, definition *definition, process run.ProcessID) error {
	for index := range e.Tasks {
		if err := ctx.Err(); err != nil {
			return err
		}
		task := &e.Tasks[index]
		if err := task.validate(definition); err != nil {
			return fmt.Errorf("%w: task %q: %w", ErrInvalidExecutionState, task.Request.Key, err)
		}
		if !e.indexTask(task.Request.Key, index) {
			return ErrInvalidExecutionState
		}
		if err := task.Invocation.Bind(process, task.Request.Key); err != nil {
			return fmt.Errorf("%w: task: %w", ErrInvalidExecutionState, err)
		}
	}
	return nil
}

func (e *executionState) restoreCoordinator(point run.RestorePoint) error {
	// The first turn precedes every task.
	if e.WorkingState.Valid() || len(e.Controls) != 0 || e.ReportedEnds == nil || e.TurnNumber == 1 && len(e.Tasks) != 0 {
		return ErrInvalidExecutionState
	}
	key, err := turnKey(e.TurnNumber)
	if err != nil {
		return fmt.Errorf("%w: coordinator key: %w", ErrInvalidExecutionState, err)
	}
	if err := e.Coordinator.Restore(point, key); err != nil {
		return fmt.Errorf("%w: coordinator: %w", ErrInvalidExecutionState, err)
	}
	return nil
}

// restoreControls matches each unanswered control to its outstanding Effect.
func (e *executionState) restoreControls(ctx context.Context, point run.RestorePoint) error {
	outstanding := make([]bool, len(e.Controls))
	for id := range point.Effects {
		if uint64(id.Index) >= uint64(len(outstanding)) || outstanding[id.Index] {
			return ErrInvalidExecutionState
		}
		outstanding[id.Index] = true
	}
	for index, receipt := range e.Controls {
		if err := ctx.Err(); err != nil {
			return err
		}
		_, known := e.positions[receipt.Control.Task]
		if !known || receipt.Control.validate() != nil || outstanding[index] != (receipt.Result == nil) {
			return ErrInvalidExecutionState
		}
		if receipt.Result != nil && (!receipt.Result.Valid() || receipt.Result.Status() == run.SettlementStatusUnknown) {
			return ErrInvalidExecutionState
		}
	}
	return nil
}
