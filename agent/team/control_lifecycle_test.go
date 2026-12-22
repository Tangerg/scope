package team

import (
	jsonv2 "encoding/json/v2"
	"errors"
	"strings"
	"testing"

	"github.com/Tangerg/scope/agent/internal/conformancetest"
	"github.com/Tangerg/scope/agent/run"
	"github.com/Tangerg/scope/agent/run/runtest"
)

func TestTeamControlsTaskThatEndedDuringCoordinatorTurn(t *testing.T) {
	refusal := run.NewFailureClassification(run.FailureKindContract, "test.child.rejected").Failure("refused")
	for _, test := range []struct {
		name  string
		ended func(run.ProcessID) run.Message
	}{
		{"signal", func(task run.ProcessID) run.Message { return run.Exit{Child: task, Termination: completed("finished")} }},
		{"cancel", func(task run.ProcessID) run.Message { return run.Rejection{Child: task, Failure: refusal} }},
	} {
		t.Run(test.name, func(t *testing.T) {
			runtime := conformancetest.Runtime(t, run.Config{})
			worker := transformed(t, runtime, "test.worker", func(value string) (string, error) { return value, nil })
			coordinator := transformed(t, runtime, "test.coordinator", func(turn Turn) (Decision, error) {
				return Decision{State: turn.State, Output: input("unused")}, nil
			})
			definition := compileTeam(t, runtime, coordinator, worker).Definition()
			execution := require(definition.Start(input("initial")))
			first := require(execution.Step(t.Context(), testTurn(1)))
			coordinatorID := require(testTurn(1).Process.Child(childStart(t, first.Effects()[0]).Key))
			firstDecision := Decision{Mode: ModeContinue, State: input("working"), Tasks: []TaskRequest{request("task", "test.worker", "value")}}
			// Nothing holds the next turn back, so it starts beside the task.
			started := require(execution.Step(t.Context(), testTurn(2, run.Exit{Child: coordinatorID, Termination: completed(firstDecision)}))).Effects()
			if len(started) != 2 {
				t.Fatalf("continuing declared %d effects", len(started))
			}
			taskSpec, nextSpec := childStart(t, started[0]), childStart(t, started[1])
			taskID := require(testTurn(1).Process.Child(taskSpec.Key))
			visible := require(nextSpec.Input.Decode[Turn]())
			if len(visible.Tasks) != 1 || visible.Tasks[0].Process == nil || *visible.Tasks[0].Process != taskID {
				t.Fatal("coordinator was not offered the admitted task")
			}
			nextCoordinator := require(testTurn(1).Process.Child(nextSpec.Key))
			control := Control{Task: taskSpec.Key}
			var expected run.Effect
			if test.name == "signal" {
				signal := require(run.NewSignal(run.SignalConfig{ID: require(run.ParseSignalID("follow-up")), Payload: input("continue")}))
				control.Signal = &signal
				expected = require(run.NewChildSignalEffect(taskID, signal))
			} else {
				control.CancelReason = new("no longer needed")
				expected = require(run.NewChildCancelEffect(taskID, *control.CancelReason))
			}
			handoff := input(strings.Repeat("w", 16<<10))
			decision := Decision{Mode: ModeContinue, State: handoff, Controls: []Control{control}}
			fourth := testTurn(4, test.ended(taskID), run.Exit{Child: nextCoordinator, Termination: completed(decision)})
			state := require(execution.Snapshot())
			transition, err := execution.Step(t.Context(), fourth)
			if err != nil {
				t.Fatalf("task end invalidated a control based on the coordinator's admitted-task view: %v", err)
			}
			actual := require(jsonv2.Marshal(transition.Effects()))
			want := require(jsonv2.Marshal([]run.Effect{expected}))
			if transition.Kind() != run.TransitionKindYield || string(actual) != string(want) {
				t.Fatalf("control lost its runtime-owned destination: %s", actual)
			}
			restored := require(definition.Restore(t.Context(), runtest.RestorePoint(input("initial"), require(execution.Snapshot()), fourth.Process, fourth.EffectID(0).Position())))
			failure := run.NewFailureClassification(run.FailureKindContract, "test.task.finished").Failure("task already exited")
			receipt := require(run.NewFailedSettlement(failure, run.Payload{}))
			resumed := require(restored.Step(t.Context(), testTurn(5, run.Completion{Effect: fourth.EffectID(0), Outcome: receipt})))
			observed := require(childStart(t, resumed.Effects()[0]).Input.Decode[Turn]())
			if len(observed.Controls) != 1 || observed.Controls[0].Result == nil || observed.Controls[0].Result.Status() != run.SettlementStatusFailed || (observed.Tasks[0].Outcome == nil) == (observed.Tasks[0].Rejection == nil) || observed.Tasks[0].Process != nil {
				t.Fatalf("next coordinator turn lost the ended task or the control rejection: %+v", observed)
			}
			handed := require(restored.Snapshot())
			saved := require(handed.Decode[executionState](stateKind))
			t.Logf("coordinating checkpoint: %d bytes", handed.Payload().Size())
			if !observed.State.Equal(handoff) || saved.WorkingState.Valid() || len(saved.Controls) != 0 {
				t.Fatal("the coordinator did not take sole ownership of its working state and receipts")
			}
			coordinating := require(definition.Restore(t.Context(), runtest.RestorePoint(input("initial"), handed, testTurn(5).Process)))
			id := require(testTurn(5).Process.Child(childStart(t, resumed.Effects()[0]).Key))
			finished := require(coordinating.Step(t.Context(), testTurn(6, run.Exit{Child: id, Termination: completed(Decision{State: input("fresh"), Output: input("done")})})))
			if output, ok := finished.Output(); !ok || !output.Equal(input("done")) {
				t.Fatal("restored coordinator lost its decision")
			}
			saved.WorkingState = handoff
			if _, err := definition.Restore(t.Context(), runtest.RestorePoint(input("initial"), require(run.NewExecutionState(stateKind, saved)), testTurn(5).Process)); !errors.Is(err, ErrInvalidExecutionState) {
				t.Fatal("restored a second owner of the coordinator state", err)
			}
			saved.WorkingState = run.Payload{}
			saved.Controls = []ControlReceipt{{Control: control, Result: &receipt}}
			if _, err := definition.Restore(t.Context(), runtest.RestorePoint(input("initial"), require(run.NewExecutionState(stateKind, saved)), testTurn(5).Process)); !errors.Is(err, ErrInvalidExecutionState) {
				t.Fatal("restored a second copy of a delivered receipt", err)
			}
			runtest.RunDefinitionConformance(t, runtest.DefinitionConformanceConfig{
				Definition: definition, Input: input("initial"), InitialTurn: testTurn(1),
				RestoredCases: []runtest.ExecutionConformanceCase{{Name: "task end before control", Point: runtest.RestorePoint(input("initial"), state, fourth.Process), Turn: fourth}},
			})
		})
	}
}
