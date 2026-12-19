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
			WorkingState: input("working"), TurnNumber: 2, WaitForTask: true,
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
		state.WaitForTask = false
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
			if _, err := definition.Restore(t.Context(), require(run.EncodeExecutionState(stateKind, state))); err != nil {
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
			s.WaitForTask = false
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
		{"control targets unadmitted task", func(s *executionState) { s.Controls[0].Control.Task = s.Tasks[1].Request.Key }},
		{"control targets rejected task", func(s *executionState) {
			s.Tasks[0].Invocation = child.Rejected(require(run.NewFailure(run.FailureKindContract, "test.child.rejected", "admission refused")))
		}},
	} {
		t.Run(row.name, func(t *testing.T) {
			state := newState()
			row.change(&state)
			if _, err := definition.Restore(t.Context(), require(run.EncodeExecutionState(stateKind, state))); !errors.Is(err, ErrInvalidExecutionState) {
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
