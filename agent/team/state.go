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

func (t taskState) project() Task {
	return Task{Request: t.Request, Process: t.Invocation.Process(), Outcome: t.Invocation.Termination(), Rejection: t.Invocation.Rejection()}
}

type executionState struct {
	WorkingState run.Payload      `json:"working_state,omitzero"`
	TurnNumber   uint64           `json:"turn_number" jsonwire:"required"`
	Coordinator  child.Invocation `json:"coordinator,omitzero"`
	Tasks        []taskState      `json:"tasks,omitempty"`
	Controls     []ControlReceipt `json:"controls,omitempty"`

	ReportedEnds *uint64 `json:"reported_ends,omitzero"`

	positions map[run.ChildKey]int
}

func (e *executionState) accept(message run.Message) bool {
	target := &e.Coordinator
	var answered run.ProcessID
	switch value := message.(type) {
	case run.Completion:
		if uint64(value.Effect.Index) >= uint64(len(e.Controls)) || e.Controls[value.Effect.Index].Result.Valid() {
			return false
		}
		e.Controls[value.Effect.Index].Result = value.Outcome
		return true
	case run.Exit:
		answered = value.Child
	case run.StartRejection:
		answered = value.Child
	}
	key, _ := answered.Key()
	if index, found := e.positions[key]; found {
		target = &e.Tasks[index].Invocation
	}
	return target.Accept(message)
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
	return slices.ContainsFunc(e.Controls, func(receipt ControlReceipt) bool { return !receipt.Result.Valid() })
}

func (e *executionState) restore(ctx context.Context, process run.ProcessID) error {
	for index := range e.Tasks {
		if err := ctx.Err(); err != nil {
			return err
		}
		task := &e.Tasks[index]
		if !e.indexTask(task.Request.Key, index) {
			return fmt.Errorf("%w: reused task key %q", run.ErrInvalidExecutionState, task.Request.Key)
		}
		if err := task.Invocation.Bind(process, task.Request.Key); err != nil {
			return err
		}
	}
	if !e.Coordinator.Valid() {
		return nil
	}
	key, err := turnKey(e.TurnNumber)
	if err != nil {
		return err
	}
	return e.Coordinator.Bind(process, key)
}
