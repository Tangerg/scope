package workflow

import (
	jsonv2 "encoding/json/v2"
	"errors"
	"strings"
	"testing"

	"github.com/Tangerg/scope/agent/internal/conformancetest"
	"github.com/Tangerg/scope/agent/internal/strategy/child"
	"github.com/Tangerg/scope/agent/run"
	"github.com/Tangerg/scope/agent/run/runtest"
)

func callRecord(t testing.TB) (*definition, executionState) {
	t.Helper()
	leaf := mustProgram(t, mustDefinition(t, "test.leaf", mustTransform(t, "identity", func(value int) (int, error) { return value, nil })), "leaf")
	stage, err := Call("call", run.ChildBinding{Program: leaf})
	if err != nil {
		t.Fatal(err)
	}
	state := executionState{Children: child.NewGroup(child.Open(run.ProcessID{}))}
	return mustDefinition(t, "test.call", stage), state
}

func withoutChildInvocation(t testing.TB, encoded run.ExecutionState) run.ExecutionState {
	t.Helper()
	var record map[string]any
	if err := jsonv2.Unmarshal(encoded.Payload().JSON(), &record); err != nil {
		t.Fatal(err)
	}
	record["children"] = []any{nil}
	stripped, err := run.NewExecutionState(executionStateKind, record)
	if err != nil {
		t.Fatal(err)
	}
	return stripped
}

// A null member never reaches its type's decoder, so a child without its
// invocation must still be refused.
func TestRestoreRejectsAChildWithoutItsInvocation(t *testing.T) {
	definition, state := callRecord(t)
	encoded, err := run.NewExecutionState(executionStateKind, state)
	if err != nil {
		t.Fatal(err)
	}
	input := mustPayload(t, 1)
	if _, err := definition.Restore(t.Context(), runtest.RestorePoint(input, encoded, testTurn(1).Process)); err != nil {
		t.Fatalf("valid child rejected: %v", err)
	}
	if _, err := definition.Restore(t.Context(), runtest.RestorePoint(input, withoutChildInvocation(t, encoded), testTurn(1).Process)); !errors.Is(err, ErrInvalidExecutionState) {
		t.Fatalf("child without invocation admitted: %v", err)
	}
}

func FuzzWorkflowRestoreRoundTrip(f *testing.F) {
	definition, state := callRecord(f)
	encoded, err := run.NewExecutionState(executionStateKind, state)
	if err != nil {
		f.Fatal(err)
	}
	input := mustPayload(f, 1)
	conformancetest.FuzzRestoreRoundTrip(f, definition, executionStateKind,
		runtest.RestorePoint(input, encoded, testTurn(1).Process),
		runtest.RestorePoint(input, withoutChildInvocation(f, encoded), testTurn(1).Process),
	)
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
			if _, restoreErr := program.Definition().Restore(t.Context(), process.RestorePoint()); restoreErr != nil {
				t.Fatal("cannot restore the pending call", restoreErr)
			}
			return
		}
	}
	t.Fatal("no checkpoint captured the pending call")
}
