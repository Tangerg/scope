package team

import (
	"errors"
	"testing"

	"github.com/Tangerg/scope/agent/internal/strategy/child"
	"github.com/Tangerg/scope/agent/run"
	"github.com/Tangerg/scope/agent/run/runtest"
)

func TestTeamRestoreAdmitsOneOwnerPerPendingOperation(t *testing.T) {
	runtime, config := validationPrograms(t)
	config.MaxTasks, config.MaxTurns = run.NewQuota(3), run.NewQuota(3)
	config.MaxConcurrentTasks, config.MaxControlsPerTurn = 3, 2
	definition := require(Compile[string, string](runtime.Compiler(), config)).Definition()
	worker := config.Workers[0].Program.Descriptor().Name()
	root := testTurn(2).Process
	old, first, second := request("historical", worker, "old"), request("first", worker, "a"), request("second", worker, "b")
	decision := testTurn(2)
	a, b, stop, again := decision.EffectID(0).Position(), decision.EffectID(1).Position(), decision.EffectID(2).Position(), decision.EffectID(3).Position()
	positions := []run.EffectPosition{a, b, stop, again}
	control := Control{Task: old.Key, CancelReason: new("stop task")}
	outcome := require(run.NewSettlement(run.SettlementStatusSucceeded, input(nil)))
	newState := func() executionState {
		return executionState{
			WorkingState: input("working"), TurnNumber: 2, ReportedExits: new(uint64(0)), Launched: 2,
			Tasks: []taskState{
				{Request: old, Invocation: child.Running(require(root.Child(old.Key)))},
				{Request: first, Invocation: child.Pending()},
				{Request: second, Invocation: child.Pending()},
			},
			Controls: []ControlReceipt{{Control: control}, {Control: control}},
		}
	}
	restore := func(s executionState, effects ...run.EffectPosition) error {
		record := require(run.NewExecutionState(stateKind, s))
		_, err := definition.Restore(t.Context(), runtest.RestorePoint(input("initial"), record, root, effects...))
		return err
	}
	for _, ids := range [][]run.EffectPosition{positions, {again, b, a, stop}} {
		if err := restore(newState(), ids...); err != nil {
			t.Fatal("valid batch", err)
		}
	}
	for name, ids := range map[string][]run.EffectPosition{
		"missing task":    {a, stop, again},
		"missing control": {a, b, stop},
		"outside batch":   {a, b, stop, {Step: 2, Index: 4}},
		"another Step":    {a, b, stop, {Step: 3, Index: 3}},
	} {
		if err := restore(newState(), ids...); !errors.Is(err, ErrInvalidExecutionState) {
			t.Errorf("%s: %v", name, err)
		}
	}
	state := newState()
	state.Tasks[1].Invocation = child.Running(require(root.Child(first.Key)))
	state.Controls[0].Result = &outcome
	if err := restore(state, b, again); err != nil {
		t.Fatal("partial receipts", err)
	}
	for _, ids := range [][]run.EffectPosition{{a, again}, {b, stop}, {b, again, a}} {
		if err := restore(state, ids...); !errors.Is(err, ErrInvalidExecutionState) {
			t.Errorf("duplicate or displaced receipts %v: %v", ids, err)
		}
	}
	state.Tasks[2].Invocation = child.Running(require(root.Child(second.Key)))
	state.Controls[1].Result = &outcome
	if err := restore(state); err != nil {
		t.Fatal("waiting after all receipts", err)
	}
	state.Controls[0].Control.Task = first.Key
	if err := restore(state); !errors.Is(err, ErrInvalidExecutionState) {
		t.Fatal("lost the decision boundary after receipts drained", err)
	}
	coordinating := func() executionState {
		s := newState()
		for index := range s.Tasks {
			s.Tasks[index].Invocation = child.Running(require(root.Child(s.Tasks[index].Request.Key)))
		}
		s.Controls = nil
		s.WorkingState = run.Payload{}
		s.Launched = 0
		s.TurnNumber = 3
		s.Coordinator = new(child.Pending())
		return s
	}
	coordinator := coordinating()
	if err := restore(coordinator, testTurn(3).EffectID(0).Position()); err != nil {
		t.Fatal("coordinator start", err)
	}
	if err := restore(coordinator, testTurn(3).EffectID(1).Position()); !errors.Is(err, ErrInvalidExecutionState) {
		t.Fatal("coordinator ordinal", err)
	}
	coordinator.Coordinator = new(child.Running(require(root.Child(require(turnKey(3))))))
	if err := restore(coordinator); err != nil {
		t.Fatal("coordinator process", err)
	}
	for _, row := range []struct {
		name   string
		change func(*executionState)
	}{
		{"too many launches", func(s *executionState) { s.Launched = 4 }},
		{"start before decision", func(s *executionState) { s.Launched = 1 }},
		{"coordinator aliases task", func(s *executionState) { s.Coordinator = new(s.Tasks[1].Invocation) }},
		{"task before the initial decision", func(s *executionState) { s.TurnNumber = 0 }},
		{"first control targets a prior turn", func(s *executionState) { s.TurnNumber = 1 }},
		{"control targets unadmitted task", func(s *executionState) { s.Controls[0].Control.Task = first.Key }},
		{"control targets rejected task", func(s *executionState) {
			s.Tasks[0].Invocation = child.Rejected(require(run.NewFailure(run.FailureKindContract, "test.child.rejected", "refused")))
		}},
		{"rejection counted as exit", func(s *executionState) {
			s.ReportedExits = new(uint64(1))
			s.Tasks[0].Invocation = child.Rejected(require(run.NewFailure(run.FailureKindContract, "test.child.rejected", "refused")))
		}},
	} {
		t.Run(row.name, func(t *testing.T) {
			s := newState()
			row.change(&s)
			if err := restore(s, positions...); !errors.Is(err, ErrInvalidExecutionState) {
				t.Fatal("contradictory progress", err)
			}
		})
	}
	for _, row := range []struct {
		name   string
		change func(*executionState)
	}{
		{"coordinator omitted observation", func(s *executionState) { s.ReportedExits = nil }},
		{"coordinator saw nonexistent outcome", func(s *executionState) { s.ReportedExits = new(uint64(1)) }},
		{"coordinator aliases control", func(s *executionState) { s.Controls = []ControlReceipt{{Control: control}} }},
	} {
		t.Run(row.name, func(t *testing.T) {
			s := coordinating()
			row.change(&s)
			if err := restore(s, testTurn(3).EffectID(0).Position()); !errors.Is(err, ErrInvalidExecutionState) {
				t.Fatal("invalid coordinator", err)
			}
		})
	}
	if err := restore(executionState{TurnNumber: 2, WorkingState: input("working")}); !errors.Is(err, ErrInvalidExecutionState) {
		t.Fatal("idle without wait", err)
	}
	finished := newState()
	finished.Tasks[1].Invocation = child.Exited(completed("done"))
	finished.ReportedExits = new(uint64(1))
	if err := restore(finished, b, stop, again); !errors.Is(err, ErrInvalidExecutionState) {
		t.Fatal("coordinator saw result of own decision", err)
	}
	finished.ReportedExits = new(uint64(0))
	finished.Controls[0].Control.Task = first.Key
	if err := restore(finished, b, stop, again); !errors.Is(err, ErrInvalidExecutionState) {
		t.Fatal("control targeted finished task of same decision", err)
	}
}

func TestProjectedTaskCannotReplaceTheRunningChild(t *testing.T) {
	process := require(run.ParseProcessID("team/worker"))
	state := taskState{Invocation: child.Running(process)}
	task := state.project()
	if task.Process == nil || *task.Process != process {
		t.Fatal("missing projected worker")
	}
	*task.Process = require(run.ParseProcessID("team/another"))
	if state.Invocation.Process() != process {
		t.Fatal("the coordinator's task projection changed the running child")
	}
}

func TestTeamWaitObservesEachExitOnceAcrossRestarts(t *testing.T) {
	runtime, config := validationPrograms(t)
	config.MaxTasks, config.MaxTurns = run.NewQuota(2), run.NewQuota(4)
	config.MaxConcurrentTasks = 2
	definition := require(Compile[string, string](runtime.Compiler(), config)).Definition()
	worker := config.Workers[0].Program.Descriptor().Name()
	left, right := request("left", worker, "a"), request("right", worker, "b")
	root := testTurn(1).Process
	leftID, rightID := require(root.Child(left.Key)), require(root.Child(right.Key))
	execution := restoredCoordinator(t, definition, []taskState{
		{Request: left, Invocation: child.Running(leftID)},
		{Request: right, Invocation: child.Running(rightID)},
	})
	first := require(root.Child(require(turnKey(2))))
	started := run.Completion{Effect: testTurn(1).EffectID(0), Outcome: require(run.NewSettlement(run.SettlementStatusSucceeded, input(first)))}
	waiting := require(execution.Step(t.Context(), testTurn(2, started, run.Exit{Child: leftID, Termination: completed("first")})))
	if waiting.EffectCount() != 0 {
		t.Fatal("task exit replaced the running coordinator")
	}
	resumed := require(definition.Restore(t.Context(), runtest.RestorePoint(input("initial"), require(execution.Snapshot()), root)))
	wait := completed(Decision{State: input("working"), Mode: ModeWait})
	next := require(resumed.Step(t.Context(), testTurn(3, run.Exit{Child: first, Termination: wait})))
	turn := childStart(t, next.Effects()[0])
	observed := require(turn.Input.Decode[Turn]())
	if observed.Number != 3 || observed.Tasks[0].Outcome == nil || observed.Tasks[1].Process == nil {
		t.Fatal("exit during coordination was lost")
	}
	second := require(root.Child(turn.Key))
	resumed = require(definition.Restore(t.Context(), runtest.RestorePoint(input("initial"), require(resumed.Snapshot()), root, testTurn(3).EffectID(0).Position())))
	waiting = require(resumed.Step(t.Context(), testTurn(4,
		run.Completion{Effect: testTurn(3).EffectID(0), Outcome: require(run.NewSettlement(run.SettlementStatusSucceeded, input(second)))},
		run.Exit{Child: second, Termination: wait},
	)))
	if waiting.EffectCount() != 0 {
		t.Fatal("previously reported exit triggered another turn")
	}
	resumed = require(definition.Restore(t.Context(), runtest.RestorePoint(input("initial"), require(resumed.Snapshot()), root)))
	next = require(resumed.Step(t.Context(), testTurn(5, run.Exit{Child: rightID, Termination: completed("second")})))
	observed = require(childStart(t, next.Effects()[0]).Input.Decode[Turn]())
	if observed.Number != 4 || observed.Tasks[0].Outcome == nil || observed.Tasks[1].Outcome == nil {
		t.Fatal("fresh result did not wake the waiting team")
	}
}

func TestTeamMatchesUnsettledActionsAfterPartialReceipts(t *testing.T) {
	runtime, config := validationPrograms(t)
	config.MaxTasks, config.MaxTurns = run.NewQuota(3), run.NewQuota(3)
	config.MaxConcurrentTasks, config.MaxControlsPerTurn = 3, 2
	definition := require(Compile[string, string](runtime.Compiler(), config)).Definition()
	worker := config.Workers[0].Program.Descriptor().Name()
	old := request("old", worker, "old")
	root := testTurn(1).Process
	process := require(root.Child(old.Key))
	e := restoredCoordinator(t, definition, []taskState{{Request: old, Invocation: child.Running(process)}})
	a, b := request("a", worker, "a"), request("b", worker, "b")
	control := Control{Task: old.Key, CancelReason: new("done")}
	turn := testTurn(2)
	decision := Decision{Mode: ModeWait, State: input("working"), Tasks: []TaskRequest{a, b}, Controls: []Control{control, control}}
	require(e.applyDecision(t.Context(), turn, decision, 0))
	receipt := func(index uint32, value any) run.Completion {
		return run.Completion{Effect: turn.EffectID(index), Outcome: require(run.NewSettlement(run.SettlementStatusSucceeded, input(value)))}
	}
	task := receipt(1, require(root.Child(b.Key)))
	stop := receipt(2, nil)
	waiting := require(e.Step(t.Context(), testTurn(3, stop, task, run.Exit{Child: process, Termination: completed("old")})))
	if waiting.EffectCount() != 0 {
		t.Fatal("partial receipts woke the coordinator")
	}
	progress := require(e.Snapshot())
	wrongStep := receipt(0, require(root.Child(a.Key)))
	wrongStep.Effect.Step++
	wrongParent := receipt(3, nil)
	wrongParent.Effect.Process = require(run.ParseProcessID("another"))
	for _, msg := range []run.Message{stop, task, wrongStep, wrongParent, receipt(4, nil), run.Exit{Child: require(wrongParent.Effect.Process.Child(b.Key)), Termination: completed("elsewhere")}} {
		restored := require(definition.Restore(t.Context(), runtest.RestorePoint(input("initial"), progress, root, turn.EffectID(0).Position(), turn.EffectID(3).Position())))
		if _, err := restored.Step(t.Context(), testTurn(4, msg)); !errors.Is(err, ErrInvalidProtocol) {
			t.Fatalf("accepted unrelated or already settled message %v: %v", msg, err)
		}
	}
	restored := require(definition.Restore(t.Context(), runtest.RestorePoint(input("initial"), progress, root, turn.EffectID(0).Position(), turn.EffectID(3).Position())))
	waiting = require(restored.Step(t.Context(), testTurn(4, receipt(0, require(root.Child(a.Key))))))
	if waiting.EffectCount() != 0 {
		t.Fatal("pending control was ignored")
	}
	restored = require(definition.Restore(t.Context(), runtest.RestorePoint(input("initial"), require(restored.Snapshot()), root, turn.EffectID(3).Position())))
	next := require(restored.Step(t.Context(), testTurn(5, receipt(3, nil))))
	observed := require(childStart(t, next.Effects()[0]).Input.Decode[Turn]())
	if observed.Tasks[0].Outcome == nil || *observed.Tasks[1].Process != require(root.Child(a.Key)) ||
		*observed.Tasks[2].Process != require(root.Child(b.Key)) || observed.Controls[0].Result == nil || observed.Controls[1].Result == nil {
		t.Fatal("settled slots did not survive in declaration order")
	}
}
