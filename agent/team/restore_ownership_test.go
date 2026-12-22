package team

import (
	"errors"
	"testing"

	"github.com/Tangerg/scope/agent/internal/strategy/child"
	"github.com/Tangerg/scope/agent/run"
	"github.com/Tangerg/scope/agent/run/runtest"
)

func TestTeamRestoreMatchesControlsToTheirOutstandingEffects(t *testing.T) {
	runtime, config := validationPrograms(t)
	config.MaxTasks, config.MaxTurns = run.NewQuota(3), run.NewQuota(3)
	config.MaxConcurrentTasks, config.MaxControlsPerTurn = 3, 2
	definition := require(Compile[string, string](runtime.Compiler(), config)).Definition()
	worker := config.Workers[0].Program.Descriptor().Name()
	root := testTurn(2).Process
	stop, again := testTurn(2).EffectID(0).Position(), testTurn(2).EffectID(1).Position()
	open := child.Open(run.ProcessID{})
	rejected := child.Rejected(run.NewFailureClassification(run.FailureKindContract, "test.child.rejected").Failure("refused"))
	old := request("historical", worker, "old")
	control := Control{Task: old.Key, CancelReason: new("stop task")}
	outcome := require(run.NewSettlement(run.SettlementStatusSucceeded, input(nil)))
	waiting := func() executionState {
		return executionState{
			WorkingState: input("working"), TurnNumber: 2, ReportedEnds: new(uint64(0)),
			Tasks: []taskState{
				{Request: old, Invocation: open},
				{Request: request("first", worker, "a"), Invocation: open},
				{Request: request("second", worker, "b"), Invocation: open},
			},
			Controls: []ControlReceipt{{Control: control}, {Control: control}},
		}
	}
	coordinating := func() executionState {
		s := waiting()
		s.WorkingState, s.Controls, s.TurnNumber = run.Payload{}, nil, 3
		s.Coordinator = new(open)
		return s
	}
	restore := func(s executionState, effects ...run.EffectPosition) error {
		record := require(run.NewExecutionState(stateKind, s))
		_, err := definition.Restore(t.Context(), runtest.RestorePoint(input("initial"), record, root, effects...))
		return err
	}
	for name, valid := range map[string]error{
		"both controls":               restore(waiting(), stop, again),
		"controls in delivery order":  restore(waiting(), again, stop),
		"coordinator beside tasks":    restore(coordinating()),
		"rejected task still targets": restore(func() executionState { s := waiting(); s.Tasks[0].Invocation = rejected; return s }(), stop, again),
		"one receipt": restore(func() executionState {
			s := waiting()
			s.Controls[0].Result = &outcome
			return s
		}(), again),
		"every receipt while tasks run": restore(func() executionState {
			s := waiting()
			s.Controls[0].Result, s.Controls[1].Result = &outcome, &outcome
			return s
		}()),
	} {
		if valid != nil {
			t.Errorf("%s: %v", name, valid)
		}
	}
	for _, row := range []struct {
		name    string
		state   func() executionState
		change  func(*executionState)
		effects []run.EffectPosition
	}{
		{"missing control", waiting, func(*executionState) {}, []run.EffectPosition{stop}},
		{"outside the controls", waiting, func(*executionState) {}, []run.EffectPosition{stop, {Step: 2, Index: 2}}},
		{"one control twice", waiting, func(*executionState) {}, []run.EffectPosition{stop, {Step: 1, Index: 0}}},
		{"settled control", waiting, func(s *executionState) { s.Controls[0].Result = &outcome }, []run.EffectPosition{stop, again}},
		{"more ends reported than reached", waiting, func(s *executionState) { s.ReportedEnds = new(uint64(1)) }, []run.EffectPosition{stop, again}},
		{"nothing to wait for", waiting, func(s *executionState) { s.Tasks, s.Controls = nil, nil }, nil},
		{"a new end that already woke the coordinator", waiting, func(s *executionState) {
			s.Controls = nil
			s.Tasks[0].Invocation = rejected
		}, nil},
		{"no turn", waiting, func(s *executionState) { s.TurnNumber = 0 }, []run.EffectPosition{stop, again}},
		{"coordinator beside an Effect", coordinating, func(*executionState) {}, []run.EffectPosition{stop}},
		{"coordinator without its observation", coordinating, func(s *executionState) { s.ReportedEnds = nil }, nil},
		{"coordinator saw a nonexistent outcome", coordinating, func(s *executionState) { s.ReportedEnds = new(uint64(1)) }, nil},
		{"coordinator beside controls", coordinating, func(s *executionState) { s.Controls = []ControlReceipt{{Control: control}} }, nil},
		{"tasks before the first decision", coordinating, func(s *executionState) { s.TurnNumber = 1 }, nil},
	} {
		t.Run(row.name, func(t *testing.T) {
			s := row.state()
			row.change(&s)
			if err := restore(s, row.effects...); !errors.Is(err, ErrInvalidExecutionState) {
				t.Fatal("contradictory progress", err)
			}
		})
	}
}

func TestProjectedTaskCannotReplaceTheRunningChild(t *testing.T) {
	process := require(run.ParseProcessID("team/worker"))
	state := taskState{Invocation: child.Open(process)}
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
		{Request: left, Invocation: child.Open(leftID)},
		{Request: right, Invocation: child.Open(rightID)},
	})
	first := require(root.Child(require(turnKey(2))))
	waiting := require(execution.Step(t.Context(), testTurn(2, run.Exit{Child: leftID, Termination: completed("first")})))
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
	resumed = require(definition.Restore(t.Context(), runtest.RestorePoint(input("initial"), require(resumed.Snapshot()), root)))
	waiting = require(resumed.Step(t.Context(), testTurn(4, run.Exit{Child: second, Termination: wait})))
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

func TestTeamKeepsDeclarationOrderThroughPartialReceipts(t *testing.T) {
	runtime, config := validationPrograms(t)
	config.MaxTasks, config.MaxTurns = run.NewQuota(3), run.NewQuota(3)
	config.MaxConcurrentTasks, config.MaxControlsPerTurn = 3, 2
	definition := require(Compile[string, string](runtime.Compiler(), config)).Definition()
	worker := config.Workers[0].Program.Descriptor().Name()
	old := request("old", worker, "old")
	root := testTurn(1).Process
	process := require(root.Child(old.Key))
	e := restoredCoordinator(t, definition, []taskState{{Request: old, Invocation: child.Open(process)}})
	a, b := request("a", worker, "a"), request("b", worker, "b")
	control := Control{Task: old.Key, CancelReason: new("done")}
	turn := testTurn(2)
	decision := Decision{Mode: ModeWait, State: input("working"), Tasks: []TaskRequest{a, b}, Controls: []Control{control, control}}
	declared := require(e.applyDecision(t.Context(), turn, decision, 0)).Effects()
	if len(declared) != 4 || childStart(t, declared[2]).Key != a.Key || childStart(t, declared[3]).Key != b.Key {
		t.Fatalf("decision declared %d effects out of order", len(declared))
	}
	receipt := func(index uint32) run.Completion {
		return run.Completion{Effect: turn.EffectID(index), Outcome: require(run.NewSettlement(run.SettlementStatusSucceeded, input(nil)))}
	}
	ended := run.Exit{Child: process, Termination: completed("old")}
	waiting := require(e.Step(t.Context(), testTurn(3, receipt(0), ended)))
	if waiting.EffectCount() != 0 {
		t.Fatal("partial receipts woke the coordinator")
	}
	point := runtest.RestorePoint(input("initial"), require(e.Snapshot()), root, receipt(1).Effect.Position())
	elsewhere := require(require(run.ParseProcessID("another")).Child(b.Key))
	for _, msg := range []run.Message{receipt(0), receipt(2), ended, run.Exit{Child: elsewhere, Termination: completed("elsewhere")}} {
		restored := require(definition.Restore(t.Context(), point))
		if _, err := restored.Step(t.Context(), testTurn(4, msg)); !errors.Is(err, ErrInvalidProtocol) {
			t.Fatalf("accepted unrelated or already settled message %v: %v", msg, err)
		}
	}
	restored := require(definition.Restore(t.Context(), point))
	next := require(restored.Step(t.Context(), testTurn(5, receipt(1))))
	observed := require(childStart(t, next.Effects()[0]).Input.Decode[Turn]())
	if observed.Tasks[0].Outcome == nil || *observed.Tasks[1].Process != require(root.Child(a.Key)) ||
		*observed.Tasks[2].Process != require(root.Child(b.Key)) || observed.Controls[0].Result == nil || observed.Controls[1].Result == nil {
		t.Fatal("settled slots did not survive in declaration order")
	}
}

func TestTeamRejectedStartWakesAWaitingCoordinator(t *testing.T) {
	runtime, config := validationPrograms(t)
	config.MaxTurns = run.NewQuota(3)
	definition := require(Compile[string, string](runtime.Compiler(), config)).Definition()
	task := request("task", config.Workers[0].Program.Descriptor().Name(), "work")
	e := restoredCoordinator(t, definition, nil)
	require(e.applyDecision(t.Context(), testTurn(2), Decision{Mode: ModeWait, State: input("working"), Tasks: []TaskRequest{task}}, 0))
	restored := require(definition.Restore(t.Context(), runtest.RestorePoint(input("initial"), require(e.Snapshot()), testTurn(2).Process)))
	refusal := run.NewFailureClassification(run.FailureKindContract, "test.child.rejected").Failure("refused")
	next := require(restored.Step(t.Context(), testTurn(3, run.Rejection{Child: require(testTurn(2).Process.Child(task.Key)), Failure: refusal})))
	observed := require(childStart(t, next.Effects()[0]).Input.Decode[Turn]())
	if len(observed.Tasks) != 1 || observed.Tasks[0].Rejection == nil || observed.Tasks[0].Rejection.Code() != refusal.Code() {
		t.Fatalf("the coordinator did not observe the refused task: %+v", observed.Tasks)
	}
}
