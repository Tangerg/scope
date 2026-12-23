package workflow

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/Tangerg/scope/agent/coordination"
	"github.com/Tangerg/scope/agent/internal/conformancetest"
	"github.com/Tangerg/scope/agent/run"
	"github.com/Tangerg/scope/agent/run/runtest"
)

func leafProgram(t testing.TB, name string, transform TransformFunc[int, int]) run.Program[run.Payload, run.Payload] {
	t.Helper()
	return mustProgram(t, mustDefinition(t, "test."+name, mustTransform(t, "work", transform)), name)
}

func increment(value int) (int, error) { return value + 1, nil }

func hourProgram(t testing.TB) run.Program[run.Payload, run.Payload] {
	t.Helper()
	program, err := coordination.CompileTimer(conformancetest.Build, coordination.TimerConfig[int]{
		Name: "test.hour", Description: "Hold a number for an hour.", Revision: "hour",
		Until: func(started time.Time, _ int) time.Time { return started.Add(time.Hour) },
	})
	if err != nil {
		t.Fatal(err)
	}
	return program.Erase()
}

func TestAttemptOutputsHoweverItsChildEnded(t *testing.T) {
	for _, test := range []struct {
		name  string
		child run.ChildBinding
		ended run.Status
	}{
		{"completed", run.ChildBinding{Program: leafProgram(t, "increment", increment)}, run.StatusCompleted},
		{"failed", run.ChildBinding{Program: leafProgram(t, "fail", func(int) (int, error) { return 0, ErrItemLimitExceeded })}, run.StatusFailed},
		{"timed out", run.ChildBinding{Program: hourProgram(t), Timeout: time.Millisecond}, run.StatusTimedOut},
		{"rejected", run.ChildBinding{Program: leafProgram(t, "refused", increment)}, run.StatusInvalid},
	} {
		t.Run(test.name, func(t *testing.T) {
			config := run.Config{ProcessAdmitter: run.ProcessAdmitterFunc(func(_ context.Context, admission run.ProcessAdmission) error {
				if admission.ProgramRef().Name() == "test.refused" {
					return errors.New("no room")
				}
				return nil
			})}
			attempt, attemptErr := Attempt[int]("step", test.child)
			call, callErr := Call("step", test.child)
			if err := errors.Join(attemptErr, callErr); err != nil {
				t.Fatal(err)
			}
			attempting := mustDefinition(t, "test.attempting", attempt)
			tried := conformancetest.Run(t, run.BindingConfig{Definition: attempting, Children: attempting.boundPrograms(), Configuration: attempting.Topology()}, config, mustPayload(t, 2))
			result := decodeCompleted[AttemptResult[int]](t, tried)
			if result.Input != 2 || result.Termination.Status() != test.ended || result.Rejection.Valid() != (test.ended == run.StatusInvalid) {
				t.Fatalf("result = %+v", result)
			}

			called, err := runtest.RunToExit(t.Context(), conformancetest.Runtime(t, config), mustProgram(t, mustDefinition(t, "test.calling", call), "calling"), mustPayload(t, 2))
			if err != nil {
				t.Fatal(err)
			}
			output, outputErr := result.Output[int]()
			if test.ended == run.StatusCompleted {
				if want := decodeCompleted[int](t, called); outputErr != nil || output != want {
					t.Fatalf("output = %d, %v, want %d", output, outputErr, want)
				}
				return
			}
			want, _ := called.Termination().Failure()
			if kept, classified := run.StepFailure(outputErr); !classified || kept.Classification() != want.Classification() {
				t.Fatalf("raised %v, and a Call fails with %v", outputErr, want)
			}
		})
	}
}

func TestAttemptResultBeforeAnyAttemptHasNoOutput(t *testing.T) {
	payload := mustPayload(t, AttemptResult[int]{Input: 2})
	if string(payload.JSON()) != `{"input":2}` {
		t.Fatalf("encoded as %s", payload.JSON())
	}
	result, err := payload.Decode[AttemptResult[int]]()
	if err != nil || result.Input != 2 || result.Termination.Valid() || result.Rejection.Valid() {
		t.Fatalf("decoded as %+v, %v", result, err)
	}
	if _, err := result.Output[int](); err == nil {
		t.Fatal("a child that never ran has an output")
	}
}
