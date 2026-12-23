package coordination

import (
	"bytes"
	"context"
	"errors"
	"testing"
	"testing/synctest"
	"time"

	"github.com/Tangerg/scope/agent/internal/conformancetest"
	"github.com/Tangerg/scope/agent/run"
	"github.com/Tangerg/scope/agent/run/runtest"
)

func pauseTimer(build run.Build) run.Program[string, string] {
	return must(CompileTimer(build, TimerConfig[string]{
		Name: "test.pause", Description: "Hold a value for the time it names.", Revision: "parse",
		Until: func(started time.Time, value string) time.Time {
			pause, err := time.ParseDuration(value)
			if err != nil {
				return time.Time{}
			}
			return started.Add(pause)
		},
	}))
}

func TestTimerHoldsItsInputUntilItsInstant(t *testing.T) {
	for _, test := range []struct {
		held    string
		elapsed time.Duration
	}{{"1h30m", 90 * time.Minute}, {"0s", 0}, {"-1h", 0}} {
		synctest.Test(t, func(t *testing.T) {
			started := time.Now()
			runtime := conformancetest.Runtime(t, run.Config{})
			output, err := runtime.Run(t.Context(), pauseTimer(runtime.Build()), test.held)
			if err != nil || output != test.held || time.Since(started) != test.elapsed {
				t.Fatalf("a timer of %s returned %q after %v: %v", test.held, output, time.Since(started), err)
			}
		})
	}
	runtime := conformancetest.Runtime(t, run.Config{})
	if _, err := runtime.Run(t.Context(), pauseTimer(runtime.Build()), "someday"); err == nil {
		t.Fatal("a timer without an instant completed")
	}
}

func TestTimerKeepsItsInstantAcrossWriters(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		started, store := time.Now(), run.NewMemoryStore()
		first := conformancetest.Runtime(t, run.Config{Store: store, CheckpointInterval: 1})
		handle := must(first.Start(t.Context(), pauseTimer(first.Build()), run.StartRequest[string]{ID: run.StartID{Scope: "test", Key: "timer"}, Input: "1h"}))
		synctest.Wait()
		time.Sleep(40 * time.Minute)
		if err := first.Close(t.Context()); err != nil {
			t.Fatal(err)
		}
		second := conformancetest.Runtime(t, run.Config{Store: store})
		recovered := must(second.Recover(t.Context(), pauseTimer(second.Build()), handle.ID()))
		must(must(recovered.Await(t.Context())).Output())
		if elapsed := time.Since(started); elapsed != time.Hour {
			t.Fatalf("a recovered timer ended after %v", elapsed)
		}
	})
}

func TestCancellationEndsATimerAtOnce(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		started := time.Now()
		runtime := conformancetest.Runtime(t, run.Config{})
		handle := must(runtime.Start(t.Context(), pauseTimer(runtime.Build()), run.StartRequest[string]{ID: run.StartID{Scope: "test", Key: "timer"}, Input: "1h"}))
		synctest.Wait()
		if err := handle.Cancel(t.Context(), run.Cancellation{Target: handle.ID(), Reason: "stop waiting"}); err != nil {
			t.Fatal(err)
		}
		if status := must(handle.Await(t.Context())).Termination().Status(); status != run.StatusCanceled || !time.Now().Equal(started) {
			t.Fatalf("a canceled timer ended %s after %v", status, time.Since(started))
		}
	})
}

func timerPoint(definition run.Definition, held string) run.RestorePoint {
	input := must(run.EncodePayload(held))
	execution := must(definition.Start(input))
	must(execution.Step(context.Background(), turn(1)))
	return runtest.RestorePoint(input, must(execution.Snapshot()), turn(1).Process)
}

func TestTimerResumesFromItsState(t *testing.T) {
	definition := pauseTimer(conformancetest.Build).Definition()
	waiting := timerPoint(definition, "2s")
	if bytes.Contains(waiting.State.Payload().JSON(), waiting.Input.JSON()) {
		t.Fatalf("the state repeats the input: %s", waiting.State.Payload().JSON())
	}
	early := turn(2)
	early.Inbox = must(run.NewInbox(must(run.NewSignal(run.SignalConfig{ID: must(run.ParseSignalID("early")), Payload: waiting.Input}))))
	runtest.RunDefinitionConformance(t, runtest.DefinitionConformanceConfig{
		Definition: definition, Input: waiting.Input, InitialTurn: turn(1), FollowingTurns: []run.Turn{early, turn(3)},
		RestoredCases: []runtest.ExecutionConformanceCase{{Name: "waiting", Point: waiting, Turn: early, FollowingTurns: []run.Turn{turn(3)}}},
	})
	conformancetest.CheckRestoreCancellation(t, definition, waiting)

	execution := must(definition.Restore(t.Context(), waiting))
	if woken := must(execution.Step(t.Context(), early)); woken.Kind() != run.TransitionKindYield || !woken.WakeAt().Equal(turn(3).At) {
		t.Fatalf("a Signal ended the wait: %s until %v", woken.Kind(), woken.WakeAt())
	}
	answer := must(run.NewSignal(run.SignalConfig{ID: must(run.ParseSignalID("answer")), Wait: must(run.ParseWaitKey("unasked")), Payload: waiting.Input}))
	if _, err := execution.Step(t.Context(), turn(3, answer)); !errors.Is(err, ErrInvalidProtocol) {
		t.Fatalf("a timer took a message it never asked for: %v", err)
	}
	for _, raw := range []string{`null`, `{}`, `{"until":"2026-01-01T00:00:00Z","held":"2s"}`} {
		point := waiting
		point.State = must(run.NewExecutionState(timerStateKind, must(run.ParsePayload([]byte(raw)))))
		if _, err := definition.Restore(t.Context(), point); !errors.Is(err, ErrInvalidExecutionState) {
			t.Errorf("state %s: %v", raw, err)
		}
	}
	if _, err := definition.Restore(t.Context(), runtest.RestorePoint(waiting.Input, waiting.State, turn(1).Process, turn(1).EffectID(0).Position())); !errors.Is(err, ErrInvalidExecutionState) {
		t.Errorf("a timer awaits an Effect: %v", err)
	}
}

func FuzzTimerRestoreRoundTrip(f *testing.F) {
	definition := pauseTimer(conformancetest.Build).Definition()
	conformancetest.FuzzRestoreRoundTrip(f, definition, timerStateKind, timerPoint(definition, "2s"))
}
