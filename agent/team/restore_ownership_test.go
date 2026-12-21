package team

import (
	"errors"
	"testing"

	"github.com/Tangerg/scope/agent/internal/strategy/child"
	"github.com/Tangerg/scope/agent/run"
)

func TestTeamRestoreAdmitsOneOwnerPerPendingOperation(t *testing.T) {
	runtime, config := validationPrograms(t)
	config.MaxTasks, config.MaxTurns = run.NewQuota(3), run.NewQuota(3)
	config.MaxConcurrentTasks, config.MaxControlsPerTurn = 3, 2
	definition := require(Compile[string, string](runtime.Compiler(), config)).Definition()
	worker := config.Workers[0].Program.Descriptor().Name()
	root := testTurn(2).Process
	newState := func() executionState {
		historical := request("historical", worker, "old")
		control := Control{Task: historical.Key, CancelReason: new("stop task")}
		return executionState{
			WorkingState: input("working"), TurnNumber: 2, ReportedExits: new(uint64(0)),
			Tasks: []taskState{
				{Request: historical, Invocation: child.Running(require(root.Child(historical.Key)))},
				{Request: request("first", worker, "a"), Invocation: child.Pending(testTurn(2).EffectID(0))},
				{Request: request("second", worker, "b"), Invocation: child.Pending(testTurn(2).EffectID(1))},
			},
			Controls: []controlState{
				{Control: control, Effect: new(testTurn(2).EffectID(2))},
				{Control: control, Effect: new(testTurn(2).EffectID(3))},
			},
		}
	}
	coordinating := func(state *executionState) {
		for index := range state.Tasks {
			state.Tasks[index].Invocation = child.Running(require(root.Child(state.Tasks[index].Request.Key)))
		}
		state.Controls = nil
		state.WorkingState = run.Payload{}
		state.TurnNumber = 3
		state.Coordinator = new(child.Pending(testTurn(3).EffectID(0)))
	}
	for _, row := range []struct {
		name   string
		change func(*executionState)
	}{
		{"pending tasks and distinct controls", func(*executionState) {}},
		{"partially accepted tasks", func(s *executionState) {
			s.Tasks[1].Invocation = child.Running(require(root.Child(s.Tasks[1].Request.Key)))
		}},
		{"partially settled controls", func(s *executionState) {
			s.Controls[0].Effect = nil
			s.Controls[0].Result = new(require(run.NewSettlement(run.SettlementStatusSucceeded, require(run.ParsePayload([]byte(`null`))))))
		}},
		{"task completed before control receipt", func(s *executionState) {
			s.Tasks[0].Invocation = child.Exited(completed("done"))
		}},
		{"coordinator request with running tasks", coordinating},
		{"coordinator process with running tasks", func(s *executionState) {
			coordinating(s)
			s.Coordinator = new(child.Running(require(root.Child(require(turnKey(s.TurnNumber))))))
		}},
	} {
		t.Run(row.name, func(t *testing.T) {
			state := newState()
			row.change(&state)
			if _, err := definition.Restore(t.Context(), run.RestorePoint{State: require(run.NewExecutionState(stateKind, state))}); err != nil {
				t.Fatalf("valid obligations rejected: %v", err)
			}
		})
	}
	foreign := require(run.ParseProcessID("other-team"))
	for _, row := range []struct {
		name   string
		change func(*executionState)
	}{
		{"task aliases task", func(s *executionState) { s.Tasks[2].Invocation = s.Tasks[1].Invocation }},
		{"control aliases task", func(s *executionState) { s.Controls[0].Effect = new(s.Tasks[1].Invocation.Request()) }},
		{"control aliases control", func(s *executionState) { s.Controls[1].Effect = s.Controls[0].Effect }},
		{"coordinator aliases task", func(s *executionState) {
			s.Coordinator = new(s.Tasks[1].Invocation)
		}},
		{"coordinator aliases control", func(s *executionState) {
			coordinating(s)
			s.Controls = []controlState{{Control: Control{Task: s.Tasks[0].Request.Key, CancelReason: new("stop task")}, Effect: new(s.Coordinator.Request())}}
		}},
		{"task has another parent", func(s *executionState) {
			s.Tasks[0].Invocation = child.Running(require(foreign.Child(s.Tasks[0].Request.Key)))
		}},
		{"request has another parent", func(s *executionState) {
			id := s.Tasks[2].Invocation.Request()
			id.Process = foreign
			s.Tasks[2].Invocation = child.Pending(id)
		}},
		{"control has another parent", func(s *executionState) { s.Controls[1].Effect.Process = foreign }},
		{"coordinator has another parent", func(s *executionState) {
			coordinating(s)
			id := s.Coordinator.Request()
			id.Process = foreign
			s.Coordinator = new(child.Pending(id))
		}},
		{"request from another step", func(s *executionState) {
			id := s.Tasks[2].Invocation.Request()
			id.Step++
			s.Tasks[2].Invocation = child.Pending(id)
		}},
		{"task ordinal changes batch origin", func(s *executionState) {
			id := s.Tasks[2].Invocation.Request()
			id.Index++
			s.Tasks[2].Invocation = child.Pending(id)
		}},
		{"task ordinal exceeds task position", func(s *executionState) {
			id := s.Tasks[1].Invocation.Request()
			id.Index = 2
			s.Tasks[1].Invocation = child.Pending(id)
		}},
		{"control ordinal changes batch origin", func(s *executionState) { s.Controls[1].Effect.Index++ }},
		{"control ordinal precedes control position", func(s *executionState) { s.Controls[1].Effect.Index = 0 }},
		{"control batch exceeds task count", func(s *executionState) { s.Controls[0].Effect.Index = 4 }},
		{"coordinator ordinal", func(s *executionState) {
			coordinating(s)
			id := s.Coordinator.Request()
			id.Index = 1
			s.Coordinator = new(child.Pending(id))
		}},
		{"task before the initial decision", func(s *executionState) { s.TurnNumber = 0 }},
		{"first control targets a task from a nonexistent prior turn", func(s *executionState) { s.TurnNumber = 1 }},
		{"idle after a decision without a pending wait", func(s *executionState) {
			s.Tasks, s.Controls, s.ReportedExits = nil, nil, nil
		}},
		{"coordinator saw a result of its own decision", func(s *executionState) {
			s.Tasks[1].Invocation = child.Exited(completed("done"))
			s.ReportedExits = new(uint64(1))
		}},
		{"new task already started before its control receipt", func(s *executionState) {
			s.Tasks[1].Invocation = child.Running(require(root.Child(s.Tasks[1].Request.Key)))
			s.Controls[0].Control.Task = s.Tasks[1].Request.Key
		}},
		{"new task already finished before its control receipt", func(s *executionState) {
			s.Tasks[1].Invocation = child.Exited(completed("done"))
			s.Controls[0].Control.Task = s.Tasks[1].Request.Key
		}},
		{"coordinator omitted its observation", func(s *executionState) {
			coordinating(s)
			s.ReportedExits = nil
		}},
		{"coordinator saw nonexistent outcome", func(s *executionState) {
			coordinating(s)
			s.ReportedExits = new(uint64(1))
		}},
		{"rejection counted as exit", func(s *executionState) {
			s.Tasks[1].Invocation = child.Rejected(require(run.NewFailure(run.FailureKindContract, "test.child.rejected", "refused")))
			s.ReportedExits = new(uint64(1))
		}},
		{"control targets unadmitted task", func(s *executionState) { s.Controls[0].Control.Task = s.Tasks[1].Request.Key }},
		{"control targets rejected task", func(s *executionState) {
			s.Tasks[0].Invocation = child.Rejected(require(run.NewFailure(run.FailureKindContract, "test.child.rejected", "admission refused")))
		}},
	} {
		t.Run(row.name, func(t *testing.T) {
			state := newState()
			row.change(&state)
			if _, err := definition.Restore(t.Context(), run.RestorePoint{State: require(run.NewExecutionState(stateKind, state))}); !errors.Is(err, ErrInvalidExecutionState) {
				t.Fatalf("contradictory obligations admitted: %v", err)
			}
		})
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
	resumed := require(definition.Restore(t.Context(), run.RestorePoint{State: require(execution.Snapshot())}))
	wait := completed(Decision{State: input("working"), Mode: ModeWait})
	next := require(resumed.Step(t.Context(), testTurn(3, run.Exit{Child: first, Termination: wait})))
	turn := childStart(t, next.Effects()[0])
	observed := require(turn.Input.Decode[Turn]())
	if observed.Number != 3 || observed.Tasks[0].Outcome == nil || observed.Tasks[1].Process == nil {
		t.Fatal("exit during coordination was lost")
	}
	second := require(root.Child(turn.Key))
	resumed = require(definition.Restore(t.Context(), run.RestorePoint{State: require(resumed.Snapshot())}))
	waiting = require(resumed.Step(t.Context(), testTurn(4,
		run.Completion{Effect: testTurn(3).EffectID(0), Outcome: require(run.NewSettlement(run.SettlementStatusSucceeded, input(second)))},
		run.Exit{Child: second, Termination: wait},
	)))
	if waiting.EffectCount() != 0 {
		t.Fatal("previously reported exit triggered another turn")
	}
	resumed = require(definition.Restore(t.Context(), run.RestorePoint{State: require(resumed.Snapshot())}))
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
		restored := require(definition.Restore(t.Context(), run.RestorePoint{State: progress}))
		if _, err := restored.Step(t.Context(), testTurn(4, msg)); !errors.Is(err, ErrInvalidProtocol) {
			t.Fatalf("accepted unrelated or already settled message %v: %v", msg, err)
		}
	}
	restored := require(definition.Restore(t.Context(), run.RestorePoint{State: progress}))
	waiting = require(restored.Step(t.Context(), testTurn(4, receipt(0, require(root.Child(a.Key))))))
	if waiting.EffectCount() != 0 {
		t.Fatal("pending control was ignored")
	}
	restored = require(definition.Restore(t.Context(), run.RestorePoint{State: require(restored.Snapshot())}))
	next := require(restored.Step(t.Context(), testTurn(5, receipt(3, nil))))
	observed := require(childStart(t, next.Effects()[0]).Input.Decode[Turn]())
	if observed.Tasks[0].Outcome == nil || *observed.Tasks[1].Process != require(root.Child(a.Key)) ||
		*observed.Tasks[2].Process != require(root.Child(b.Key)) || observed.Controls[0].Result == nil || observed.Controls[1].Result == nil {
		t.Fatal("settled slots did not survive in declaration order")
	}
}
