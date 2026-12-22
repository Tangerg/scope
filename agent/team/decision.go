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
	// ModeContinue starts the next turn after control receipts, while tasks run.
	ModeContinue Mode = "continue"
	// ModeWait starts the next turn after at least one more task ends, whether it
	// exits or its start is rejected.
	ModeWait Mode = "wait"
)

// JSONSchemaEnum lists the decided modes. A completing Decision omits the
// member, so the undecided zero value never appears on the wire.
func (Mode) JSONSchemaEnum() []string { return []string{string(ModeContinue), string(ModeWait)} }

func (m Mode) decided() bool { return slices.Contains(m.JSONSchemaEnum(), string(m)) }

func (m Mode) Valid() bool { return m == ModeUndecided || m.decided() }

func (m Mode) String() string {
	if m == ModeUndecided {
		return "undecided"
	}
	return enum.String(m)
}

// TaskRequest starts a new bounded execution of a configured worker. To follow
// up on a completed task, choose a new Key and carry the previous result in
// Input. Terminal Processes are immutable; continuation has a new lifecycle.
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

// Task shows how a request stands. Process is present while its child runs;
// afterwards exactly one of Outcome and Rejection is.
type Task struct {
	Request   TaskRequest     `json:"request"`
	Process   run.ProcessID   `json:"process,omitzero"`
	Outcome   run.Termination `json:"outcome,omitzero"`
	Rejection run.Failure     `json:"rejection,omitzero"`
}

// Control targets a task from an earlier decision. Exactly one of Signal and
// CancelReason is present. Signal uses the recipient's own input contract and
// caller-stable identity; cancellation is intent, not proof of resource release.
// A task may exit, or its start be rejected, during the coordinator turn; the
// runtime then decides the control's receipt without invalidating the decision.
type Control struct {
	Task         run.ChildKey `json:"task"`
	Signal       run.Signal   `json:"signal,omitzero"`
	CancelReason string       `json:"cancel_reason,omitempty"`
}

// ControlReceipt pairs a control with its settlement, which is absent until the
// Runtime decides it.
type ControlReceipt struct {
	Control Control        `json:"control"`
	Result  run.Settlement `json:"result,omitzero"`
}

// Turn is the coordinator's complete portable input. Tasks are cumulative and
// request ordered. Controls contains the previous decision's control receipts.
// State is explicit working memory; a Decision replaces it in full. Workers
// exposes the exact configured input/output contracts without execution grants.
// Facts arriving while this turn runs are visible in the following turn.
type Turn struct {
	Number   uint64           `json:"number"`
	State    run.Payload      `json:"state"`
	Workers  []run.Descriptor `json:"workers"`
	Tasks    []Task           `json:"tasks"`
	Controls []ControlReceipt `json:"controls"`
}

// Decision is the coordinator's output contract. The entire batch is validated
// before any action is declared. A present Output completes the collaboration
// and cancels unfinished descendants; it admits no Mode or actions. Otherwise
// Mode chooses how the next turn starts. An explicit JSON null is a present
// Output. Input and Output retain the configured domain schemas.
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
