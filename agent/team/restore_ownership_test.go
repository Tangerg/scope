package team

import (
	"errors"
	"testing"

	"github.com/Tangerg/scope/agent/internal/strategy/child"
	"github.com/Tangerg/scope/agent/run"
)

func TestProjectedTaskCannotReplaceTheRunningChild(t *testing.T) {
	process := must(run.ParseProcessID("team/worker"))
	state := taskState{Invocation: child.Open(process)}
	task := state.project()
	if task.Process != process {
		t.Fatal("missing projected worker")
	}
	task.Process = must(run.ParseProcessID("team/another"))
	if state.Invocation.Process() != process {
		t.Fatal("the coordinator's task projection changed the running child")
	}
}

func TestTeamWaitObservesEachExitOnceAcrossRestarts(t *testing.T) {
	runtime, config := validationPrograms(t)
	config.MaxTasks, config.MaxTurns = run.NewQuota(2), run.NewQuota(4)
	config.MaxConcurrentTasks = 2
	definition := must(Compile[string, string](runtime.Build(), config)).Definition()
	worker := config.Workers[0].Program.Descriptor().Name()
	left, right := request("left", worker, "a"), request("right", worker, "b")
	root := testTurn(1).Process
	leftID, rightID := must(root.Child(left.Key)), must(root.Child(right.Key))
	execution := restoredCoordinator(t, definition, []taskState{
		{Request: left, Invocation: child.Open(leftID)},
		{Request: right, Invocation: child.Open(rightID)},
	})
	first := must(root.Child(must(turnKey(2))))
	waiting := must(execution.Step(t.Context(), testTurn(2, run.Exit{Child: leftID, Termination: completed("first")})))
	if waiting.EffectCount() != 0 {
		t.Fatal("task exit replaced the running coordinator")
	}
	resumed := must(definition.Restore(t.Context(), run.RestorePoint{Process: root, Input: input("initial"), State: must(execution.Snapshot())}))
	wait := completed(Decision{State: input("working"), Mode: ModeWait})
	next := must(resumed.Step(t.Context(), testTurn(3, run.Exit{Child: first, Termination: wait})))
	turn := childStart(t, next.Effects()[0])
	observed := must(turn.Input.Decode[Turn]())
	if observed.Number != 3 || !observed.Tasks[0].Outcome.Valid() || !observed.Tasks[1].Process.Valid() {
		t.Fatal("exit during coordination was lost")
	}
	second := must(root.Child(turn.Key))
	resumed = must(definition.Restore(t.Context(), run.RestorePoint{Process: root, Input: input("initial"), State: must(resumed.Snapshot())}))
	waiting = must(resumed.Step(t.Context(), testTurn(4, run.Exit{Child: second, Termination: wait})))
	if waiting.EffectCount() != 0 {
		t.Fatal("previously reported exit triggered another turn")
	}
	resumed = must(definition.Restore(t.Context(), run.RestorePoint{Process: root, Input: input("initial"), State: must(resumed.Snapshot())}))
	next = must(resumed.Step(t.Context(), testTurn(5, run.Exit{Child: rightID, Termination: completed("second")})))
	observed = must(childStart(t, next.Effects()[0]).Input.Decode[Turn]())
	if observed.Number != 4 || !observed.Tasks[0].Outcome.Valid() || !observed.Tasks[1].Outcome.Valid() {
		t.Fatal("fresh result did not wake the waiting team")
	}
}

func TestTeamKeepsDeclarationOrderThroughPartialReceipts(t *testing.T) {
	runtime, config := validationPrograms(t)
	config.MaxTasks, config.MaxTurns = run.NewQuota(3), run.NewQuota(3)
	config.MaxConcurrentTasks, config.MaxControlsPerTurn = 3, 2
	definition := must(Compile[string, string](runtime.Build(), config)).Definition()
	worker := config.Workers[0].Program.Descriptor().Name()
	old := request("old", worker, "old")
	root := testTurn(1).Process
	process := must(root.Child(old.Key))
	e := restoredCoordinator(t, definition, []taskState{{Request: old, Invocation: child.Open(process)}})
	a, b := request("a", worker, "a"), request("b", worker, "b")
	control := Control{Task: old.Key, CancelReason: "done"}
	turn := testTurn(2)
	decision := Decision{Mode: ModeWait, State: input("working"), Tasks: []TaskRequest{a, b}, Controls: []Control{control, control}}
	declared := must(e.applyDecision(t.Context(), turn, decision)).Effects()
	if len(declared) != 4 || childStart(t, declared[2]).Key != a.Key || childStart(t, declared[3]).Key != b.Key {
		t.Fatalf("decision declared %d effects out of order", len(declared))
	}
	receipt := func(index uint32) run.Completion {
		return run.Completion{Effect: turn.EffectID(index), Outcome: must(run.NewSettlement(run.SettlementStatusSucceeded, input(nil)))}
	}
	ended := run.Exit{Child: process, Termination: completed("old")}
	waiting := must(e.Step(t.Context(), testTurn(3, receipt(0), ended)))
	if waiting.EffectCount() != 0 {
		t.Fatal("partial receipts woke the coordinator")
	}
	point := run.RestorePoint{Process: root, Input: input("initial"), State: must(e.Snapshot())}
	elsewhere := must(must(run.ParseProcessID("another")).Child(b.Key))
	for _, message := range []run.Message{receipt(0), receipt(2), ended, run.Exit{Child: elsewhere, Termination: completed("elsewhere")}} {
		restored := must(definition.Restore(t.Context(), point))
		if _, err := restored.Step(t.Context(), testTurn(4, message)); !errors.Is(err, ErrInvalidProtocol) {
			t.Fatalf("accepted unrelated or already settled message %v: %v", message, err)
		}
	}
	restored := must(definition.Restore(t.Context(), point))
	next := must(restored.Step(t.Context(), testTurn(5, receipt(1))))
	observed := must(childStart(t, next.Effects()[0]).Input.Decode[Turn]())
	if !observed.Tasks[0].Outcome.Valid() || observed.Tasks[1].Process != must(root.Child(a.Key)) ||
		observed.Tasks[2].Process != must(root.Child(b.Key)) || !observed.Controls[0].Result.Valid() || !observed.Controls[1].Result.Valid() {
		t.Fatal("settled slots did not survive in declaration order")
	}
}

func TestTeamRejectedStartWakesAWaitingCoordinator(t *testing.T) {
	runtime, config := validationPrograms(t)
	config.MaxTurns = run.NewQuota(3)
	definition := must(Compile[string, string](runtime.Build(), config)).Definition()
	task := request("task", config.Workers[0].Program.Descriptor().Name(), "work")
	e := restoredCoordinator(t, definition, nil)
	must(e.applyDecision(t.Context(), testTurn(2), Decision{Mode: ModeWait, State: input("working"), Tasks: []TaskRequest{task}}))
	restored := must(definition.Restore(t.Context(), run.RestorePoint{Process: testTurn(2).Process, Input: input("initial"), State: must(e.Snapshot())}))
	refusal := run.NewFailureClassification(run.FailureKindContract, "test.child.rejected").Failure("refused")
	next := must(restored.Step(t.Context(), testTurn(3, run.StartRejection{Child: must(testTurn(2).Process.Child(task.Key)), Failure: refusal})))
	observed := must(childStart(t, next.Effects()[0]).Input.Decode[Turn]())
	if len(observed.Tasks) != 1 || observed.Tasks[0].Rejection.Code() != refusal.Code() {
		t.Fatalf("the coordinator did not observe the refused task: %+v", observed.Tasks)
	}
}
