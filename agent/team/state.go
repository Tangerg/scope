package team

import (
	"context"
	"fmt"

	"github.com/Tangerg/scope/agent/internal/strategy/awaited"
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

	// The latest decision appends a suffix of Tasks before issuing Controls.
	// Its boundary matters even after all receipts arrive: a control may
	// target only a task the coordinator saw before making the decision.
	Launched uint32 `json:"launched" jsonwire:"required"`

	// The coordinator observes a prefix of the exit history. A continuing
	// decision releases the observation as soon as it stops depending on it.
	ReportedExits *uint64 `json:"reported_exits,omitzero"`

	// Task order is append-only. Indexes are projections, rebuilt
	// from the declarations on restore and never part of a snapshot.
	positions    map[run.ChildKey]int
	decisionStep uint64
	nextReceipt  int
}

func (e executionState) batchStart() int { return len(e.Tasks) - int(e.Launched) }

// An action's position is fixed by the decision, regardless of receipt order.
func (e executionState) action(index uint32) (*taskState, *ControlReceipt) {
	if index < e.Launched {
		return &e.Tasks[e.batchStart()+int(index)], nil
	}
	offset := index - e.Launched
	if uint64(offset) < uint64(len(e.Controls)) {
		return nil, &e.Controls[offset]
	}
	return nil, nil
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
	exits       uint64
}

func (e executionState) progress() taskProgress {
	var progress taskProgress
	for index := range e.Tasks {
		invocation := e.Tasks[index].Invocation
		if !invocation.Done() {
			progress.outstanding++
		} else if invocation.Termination().Valid() {
			progress.exits++
		}
	}
	return progress
}

func (e executionState) waiting(progress taskProgress) bool {
	return e.ReportedExits != nil && progress.exits == *e.ReportedExits && progress.outstanding != 0
}

// Once a start or control has a receipt it can never become pending
// again. Skip the settled prefix even when receipts arrive out of order.
func (e *executionState) pending() bool {
	for e.nextReceipt < len(e.Tasks) {
		if e.Tasks[e.nextReceipt].Invocation.Starting() {
			return true
		}
		e.nextReceipt++
	}
	for e.nextReceipt-len(e.Tasks) < len(e.Controls) {
		if e.Controls[e.nextReceipt-len(e.Tasks)].Result == nil {
			return true
		}
		e.nextReceipt++
	}
	return false
}

func (e executionState) controlTarget(key run.ChildKey) bool {
	index, found := e.positions[key]
	return found && index < e.batchStart() && !e.Tasks[index].Invocation.Rejection().Valid()
}

func (e *executionState) restore(ctx context.Context, definition *definition, point run.RestorePoint) error {
	if !definition.maxTurns.Allows(e.TurnNumber) || !definition.maxTasks.Allows(uint64(len(e.Tasks))) ||
		uint64(len(e.Controls)) > uint64(definition.maxControlsPerTurn) || e.Launched > definition.maxConcurrentTasks || uint64(e.Launched) > uint64(len(e.Tasks)) {
		return ErrInvalidExecutionState
	}
	if e.Coordinator == nil {
		checked, err := definition.descriptor.AdmitInput(e.WorkingState)
		if err != nil {
			return err
		}
		e.WorkingState = checked
	}
	if e.TurnNumber == 0 {
		if e.Coordinator != nil || e.ReportedExits != nil || len(e.Tasks) != 0 || len(e.Controls) != 0 {
			return ErrInvalidExecutionState
		}
		return awaited.None(point, ErrInvalidExecutionState)
	}
	if e.TurnNumber == 1 && e.batchStart() != 0 {
		return ErrInvalidExecutionState
	}
	if err := e.restoreBatch(ctx, definition, point); err != nil {
		return err
	}
	progress := e.progress()
	if progress.outstanding > uint64(definition.maxConcurrentTasks) {
		return ErrInvalidExecutionState
	}
	if e.ReportedExits != nil && *e.ReportedExits > 0 {
		// A task declared by this decision could not have appeared in
		// the input that produced it, even if it has already exited.
		prior := progress.exits
		for i := e.batchStart(); i < len(e.Tasks); i++ {
			if e.Tasks[i].Invocation.Termination().Valid() {
				prior--
			}
		}
		if *e.ReportedExits > prior {
			return ErrInvalidExecutionState
		}
	}
	if e.Coordinator == nil && !e.pending() && !e.waiting(progress) {
		return ErrInvalidExecutionState
	}
	return nil
}

func (e *executionState) restoreBatch(ctx context.Context, definition *definition, point run.RestorePoint) error {
	outstanding := 0
	if e.Coordinator != nil {
		if e.WorkingState.Valid() || len(e.Controls) != 0 || e.Launched != 0 || e.ReportedExits == nil {
			return ErrInvalidExecutionState
		}
		key, err := turnKey(e.TurnNumber)
		if err != nil {
			return fmt.Errorf("%w: coordinator key: %w", ErrInvalidExecutionState, err)
		}
		if err := e.Coordinator.RestoreSingle(point, key); err != nil {
			return fmt.Errorf("%w: coordinator: %w", ErrInvalidExecutionState, err)
		}
	} else {
		for id := range point.Effects {
			if e.decisionStep != 0 && id.Step != e.decisionStep {
				return ErrInvalidExecutionState
			}
			task, control := e.action(id.Index)
			if task != nil {
				if !task.Invocation.Starting() {
					return ErrInvalidExecutionState
				}
			} else if control == nil || control.Result != nil {
				return ErrInvalidExecutionState
			}
			e.decisionStep = id.Step
			outstanding++
		}
	}
	first := e.batchStart()
	e.nextReceipt = first
	for index := range e.Tasks {
		if err := ctx.Err(); err != nil {
			return err
		}
		task := &e.Tasks[index]
		if err := task.validate(definition); err != nil {
			return err
		}
		if !e.indexTask(task.Request.Key, index) {
			return ErrInvalidExecutionState
		}
		if task.Invocation.Starting() {
			if index < first {
				return ErrInvalidExecutionState
			}
			outstanding--
		} else if !task.Invocation.Done() {
			if err := task.Invocation.BindRunning(point.Process(), task.Request.Key); err != nil {
				return fmt.Errorf("%w: task: %w", ErrInvalidExecutionState, err)
			}
		}
	}
	for _, receipt := range e.Controls {
		if err := ctx.Err(); err != nil {
			return err
		}
		if receipt.Control.validate() != nil || !e.controlTarget(receipt.Control.Task) {
			return ErrInvalidExecutionState
		}
		if receipt.Result == nil {
			outstanding--
		} else if !receipt.Result.Valid() || receipt.Result.Status() == run.SettlementStatusUnknown {
			return ErrInvalidExecutionState
		}
	}
	if outstanding != 0 {
		return ErrInvalidExecutionState
	}
	return nil
}
