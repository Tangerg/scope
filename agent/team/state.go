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
	WorkingState run.Payload       `json:"working_state,omitzero"`
	TurnNumber   uint64            `json:"turn_number"`
	Coordinator  *child.Invocation `json:"coordinator,omitzero"`
	Tasks        []taskState       `json:"tasks,omitempty"`
	Controls     []controlState    `json:"controls,omitempty"`

	// The coordinator observes a prefix of the exit history. A continuing
	// decision releases the observation as soon as it stops depending on it.
	ReportedExits *uint64 `json:"reported_exits,omitzero"`

	// Task order is append-only. Indexes are projections, rebuilt
	// from the declarations on restore and never part of a snapshot.
	positions   map[run.ChildKey]int
	batchStart  int
	nextReceipt int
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
		if e.Tasks[e.nextReceipt].Invocation.Request().Valid() {
			return true
		}
		e.nextReceipt++
	}
	for e.nextReceipt-len(e.Tasks) < len(e.Controls) {
		if e.Controls[e.nextReceipt-len(e.Tasks)].Effect != nil {
			return true
		}
		e.nextReceipt++
	}
	return false
}

func (e executionState) controlTarget(key run.ChildKey) (taskState, bool) {
	index, found := e.positions[key]
	if !found || index >= e.batchStart {
		return taskState{}, false
	}
	task := e.Tasks[index]
	return task, !task.Invocation.Rejection().Valid()
}

func (e *executionState) validate(ctx context.Context, definition *definition) error {
	if !definition.maxTurns.Allows(e.TurnNumber) || !definition.maxTasks.Allows(uint64(len(e.Tasks))) ||
		uint64(len(e.Controls)) > uint64(definition.maxControlsPerTurn) {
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
		return nil
	}
	if err := e.restoreBatch(ctx, definition); err != nil {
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
		for i := e.batchStart; i < len(e.Tasks); i++ {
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

func (e *executionState) restoreBatch(ctx context.Context, definition *definition) error {
	var claims obligationClaims
	if e.Coordinator != nil {
		if e.WorkingState.Valid() || len(e.Controls) != 0 || e.ReportedExits == nil ||
			e.Coordinator.ValidateSingle(func() (run.ChildKey, error) { return turnKey(e.TurnNumber) }) != nil ||
			!claims.claimInvocation(*e.Coordinator, 0) {
			return ErrInvalidExecutionState
		}
	}
	for index := range e.Tasks {
		if err := ctx.Err(); err != nil {
			return err
		}
		task := &e.Tasks[index]
		if err := task.validate(definition); err != nil {
			return err
		}
		if e.Coordinator != nil && task.Invocation.Request().Valid() {
			return ErrInvalidExecutionState
		}
		if !e.indexTask(task.Request.Key, index) || !claims.claimInvocation(task.Invocation, index) {
			return ErrInvalidExecutionState
		}
	}
	for index, control := range e.Controls {
		if err := ctx.Err(); err != nil {
			return err
		}
		if !control.valid() || control.Effect != nil && !claims.claimEffect(*control.Effect, len(e.Tasks)+index) {
			return ErrInvalidExecutionState
		}
	}
	first := len(e.Tasks)
	if e.Coordinator == nil && claims.step != 0 {
		first = claims.first
	}
	// No task can predate the first coordinator decision.
	if e.TurnNumber == 1 {
		if first != 0 && (e.Coordinator != nil || claims.step != 0) {
			return ErrInvalidExecutionState
		}
		first = 0
	}
	if first > len(e.Tasks) {
		return ErrInvalidExecutionState
	}
	e.batchStart, e.nextReceipt = first, first
	for _, control := range e.Controls {
		if _, ok := e.controlTarget(control.Control.Task); !ok {
			return ErrInvalidExecutionState
		}
	}
	return nil
}
