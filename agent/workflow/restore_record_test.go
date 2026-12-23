package workflow

import (
	"errors"
	"strings"
	"testing"

	"github.com/Tangerg/scope/agent/internal/conformancetest"
	"github.com/Tangerg/scope/agent/run"
	"github.com/Tangerg/scope/agent/run/runtest"
)

func TestRestoreRejectsAnUnreadableState(t *testing.T) {
	call, err := Call("call", run.ChildBinding{Program: leafProgram(t, "increment", increment)})
	if err != nil {
		t.Fatal(err)
	}
	definition := mustDefinition(t, "test.call", call)
	restore := func(raw string) error {
		state, err := run.NewExecutionState(executionStateKind, mustParse(t, raw))
		if err != nil {
			t.Fatal(err)
		}
		_, err = definition.Restore(t.Context(), run.RestorePoint{Process: testTurn(1).Process, Input: mustPayload(t, 1), State: state})
		return err
	}
	if err := restore(`{"stage_index":0,"children":["open"]}`); err != nil {
		t.Fatalf("a state some Step yields was refused: %v", err)
	}
	for name, raw := range map[string]string{
		"unknown member":           `{"stage_index":0,"children":["open"],"unknown":true}`,
		"no stage":                 `{"children":["open"]}`,
		"no children":              `{"stage_index":0}`,
		"child without invocation": `{"stage_index":0,"children":[null]}`,
	} {
		if err := restore(raw); !errors.Is(err, run.ErrInvalidExecutionState) {
			t.Errorf("%s: %v", name, err)
		}
	}
}

func TestCallTransfersItsInputToTheDeclaredChild(t *testing.T) {
	runtime := conformancetest.Runtime(t, run.Config{CheckpointInterval: 1})
	input := strings.Repeat("x", 16<<10)
	leaf := mustProgram(t, mustDefinition(t, "test.read", mustTransform(t, "size", func(value string) (int, error) {
		return len(value), nil
	})), "size")
	call, err := Call("read", run.ChildBinding{Program: leaf})
	if err != nil {
		t.Fatal(err)
	}
	program := mustProgram(t, mustDefinition(t, "test.handoff", call), "call")
	result, err := runtest.RunToExit(t.Context(), runtime, program, mustPayload(t, input))
	if err != nil || decodeCompleted[int](t, result) != len(input) {
		t.Fatal("child did not receive its full input", err)
	}
	log, err := runtime.History(t.Context(), result.ProcessID())
	if err != nil {
		t.Fatal(err)
	}
	for _, entry := range log.Entries {
		checkpoint, ok := entry.Record.(run.Checkpoint)
		if !ok {
			continue
		}
		for _, process := range checkpoint.Processes {
			if process.Started.Process != result.ProcessID() || !process.State.Valid() {
				continue
			}
			saved, decodeErr := process.State.Decode[executionState](executionStateKind)
			if decodeErr != nil {
				t.Fatal(decodeErr)
			}
			if saved.Children.Len() == 0 {
				continue
			}
			if size := process.State.Payload().Size(); size >= len(input) {
				t.Fatalf("waiting workflow state of %d bytes retained the input already handed to its child", size)
			}
			if _, restoreErr := program.Definition().Restore(t.Context(), run.RestorePoint{Process: process.Started.Process, Input: process.Started.Input, State: process.State}); restoreErr != nil {
				t.Fatal("cannot restore the pending call", restoreErr)
			}
			return
		}
	}
	t.Fatal("no checkpoint captured the pending call")
}
