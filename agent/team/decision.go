package team

import (
	"fmt"
	"slices"
	"strings"

	"github.com/Tangerg/scope/agent/internal/enum"
	"github.com/Tangerg/scope/agent/run"
)

type Mode string

const (
	ModeUndecided Mode = ""
	// ModeContinue starts the next turn once the controls have their receipts,
	// while tasks run.
	ModeContinue Mode = "continue"
	// ModeWait starts the next turn once one more task has ended, or its start
	// was rejected.
	ModeWait Mode = "wait"
)

func (Mode) JSONSchemaEnum() []string { return []string{string(ModeContinue), string(ModeWait)} }

func (m Mode) decided() bool { return slices.Contains(m.JSONSchemaEnum(), string(m)) }

func (m Mode) Valid() bool { return m == ModeUndecided || m.decided() }

func (m Mode) String() string {
	if m == ModeUndecided {
		return "undecided"
	}
	return enum.String(m)
}

// TaskRequest starts a worker. To follow up on a task that has ended, start
// another one with a new Key and the earlier result in its Input.
type TaskRequest struct {
	Key    run.ChildKey `json:"key"`
	Worker string       `json:"worker"`
	Input  run.Payload  `json:"input"`
}

func (t TaskRequest) spec(worker run.ChildBinding) (run.ChildSpec, error) {
	if !t.Key.Valid() || strings.HasPrefix(t.Key.String(), turnPrefix) {
		return run.ChildSpec{}, fmt.Errorf("%w: task key %q is empty or reserved", ErrInvalidDecision, t.Key)
	}
	if !worker.Valid() {
		return run.ChildSpec{}, fmt.Errorf("%w: unknown worker %q", ErrInvalidDecision, t.Worker)
	}
	spec, err := worker.Spec(t.Key, t.Input)
	if err != nil {
		return run.ChildSpec{}, fmt.Errorf("%w: task input: %w", ErrInvalidDecision, err)
	}
	return spec, nil
}

// Task is the state of a request. Process is set while the child runs, and then
// exactly one of Outcome and Rejection.
type Task struct {
	Request   TaskRequest     `json:"request"`
	Process   run.ProcessID   `json:"process,omitzero"`
	Outcome   run.Termination `json:"outcome,omitzero"`
	Rejection run.Failure     `json:"rejection,omitzero"`
}

// Control sends a Signal to a task of an earlier Decision or cancels it;
// exactly one of Signal and CancelReason is set. The task may end first, which
// fails the Control but not the Decision.
type Control struct {
	Task         run.ChildKey `json:"task"`
	Signal       run.Signal   `json:"signal,omitzero"`
	CancelReason string       `json:"cancel_reason,omitempty"`
}

// ControlReceipt is a Control with its outcome. Result is absent until there is
// one.
type ControlReceipt struct {
	Control Control        `json:"control"`
	Result  run.Settlement `json:"result,omitzero"`
}

// Turn is the input of the coordinator. Tasks holds every task so far, in the
// order they were requested, and Controls the receipts of the previous
// Decision. State is what that Decision returned. Anything that happens during
// this turn appears in the next one.
type Turn struct {
	Number   uint64           `json:"number"`
	State    run.Payload      `json:"state"`
	Workers  []run.Descriptor `json:"workers"`
	Tasks    []Task           `json:"tasks"`
	Controls []ControlReceipt `json:"controls"`
}

// Decision is the output of the coordinator. It is validated as a whole before
// any of it takes effect. With an Output, which can be JSON null, the team
// completes and cancels unfinished tasks; Mode, Tasks, and Controls must then
// be empty. Otherwise Mode says when the next turn starts.
type Decision struct {
	Mode     Mode          `json:"mode,omitzero"`
	State    run.Payload   `json:"state"`
	Tasks    []TaskRequest `json:"tasks,omitempty"`
	Controls []Control     `json:"controls,omitempty"`
	Output   run.Payload   `json:"output,omitzero"`
}

func (d Decision) completes() bool { return d.Output.Valid() }

func (d Decision) validateShape() error {
	if d.completes() {
		if d.Mode != ModeUndecided || len(d.Tasks) != 0 || len(d.Controls) != 0 {
			return fmt.Errorf("%w: Output admits no Mode, task or control", ErrInvalidDecision)
		}
		return nil
	}
	if !d.Mode.decided() {
		return fmt.Errorf("%w: %s Mode without an Output", ErrInvalidDecision, d.Mode)
	}
	return nil
}

func (c Control) validate() error {
	if !c.Task.Valid() || c.Signal.Valid() == (c.CancelReason != "") {
		return fmt.Errorf("%w: a control requires a task and either a Signal or a cancel reason", ErrInvalidDecision)
	}
	if !c.Signal.Valid() && !run.ValidTerminationReason(c.CancelReason) {
		return fmt.Errorf("%w: invalid cancel reason", ErrInvalidDecision)
	}
	return nil
}

func (c Control) effect(parent run.ProcessID) (run.Effect, error) {
	if err := c.validate(); err != nil {
		return run.Effect{}, err
	}
	id, err := parent.Child(c.Task)
	if err != nil {
		return run.Effect{}, err
	}
	if c.Signal.Valid() {
		return run.NewChildSignalEffect(id, c.Signal)
	}
	return run.NewChildCancelEffect(id, c.CancelReason)
}
