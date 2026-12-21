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

func singleChildRecord(t testing.TB) (*definition, executionState) {
	t.Helper()
	leaf := mustProgram(t, mustDefinition(t, "test.leaf", mustTransform(t, "identity", func(value int) (int, error) { return value, nil })), "leaf")
	stage, err := Call(CallConfig{ID: "call", Child: run.ChildBinding{Program: leaf}})
	if err != nil {
		t.Fatal(err)
	}
	state := executionState{Child: &singleChild{Invocation: child.Pending()}}
	return mustDefinition(t, "test.call", stage), state
}

func withoutChildInvocation(t testing.TB, encoded run.ExecutionState) run.ExecutionState {
	t.Helper()
	var record map[string]any
	if err := jsonv2.Unmarshal(encoded.Payload().JSON(), &record); err != nil {
		t.Fatal(err)
	}
	delete(record["child"].(map[string]any), "invocation")
	stripped, err := run.NewExecutionState(executionStateKind, record)
	if err != nil {
		t.Fatal(err)
	}
	return stripped
}

// An absent member never reaches its type's decoder, so a single child without
// its invocation must still be refused.
func TestRestoreRejectsASingleChildWithoutItsInvocation(t *testing.T) {
	definition, state := singleChildRecord(t)
	encoded, err := state.snapshot()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := definition.Restore(t.Context(), runtest.RestorePoint(encoded, testTurn(1).Process, testTurn(1).EffectID(0).Position())); err != nil {
		t.Fatalf("valid single child rejected: %v", err)
	}
	if _, err := definition.Restore(t.Context(), runtest.RestorePoint(withoutChildInvocation(t, encoded), testTurn(1).Process, testTurn(1).EffectID(0).Position())); !errors.Is(err, ErrInvalidExecutionState) {
		t.Fatalf("single child without invocation admitted: %v", err)
	}
}

func FuzzWorkflowRestoreRoundTrip(f *testing.F) {
	definition, state := singleChildRecord(f)
	encoded, err := state.snapshot()
	if err != nil {
		f.Fatal(err)
	}
	conformancetest.FuzzRestoreRoundTrip(f, definition, executionStateKind, runtest.RestorePoint(encoded, testTurn(1).Process, testTurn(1).EffectID(0).Position()), runtest.RestorePoint(withoutChildInvocation(f, encoded), testTurn(1).Process, testTurn(1).EffectID(0).Position()))
}

func TestCallTransfersItsInputToTheDeclaredChild(t *testing.T) {
	runtime := conformancetest.Runtime(t, run.Config{CheckpointInterval: 1})
	input := strings.Repeat("x", 16<<10)
	leaf := mustProgram(t, mustDefinition(t, "test.read", mustTransform(t, "size", func(value string) (int, error) {
		return len(value), nil
	})), "size")
	call, err := Call(CallConfig{ID: "read", Child: run.ChildBinding{Program: leaf}})
	if err != nil {
		t.Fatal(err)
	}
	program := mustProgram(t, mustDefinition(t, "test.handoff", call), "call")
	result, err := runtest.Observe(t.Context(), runtime, program, mustPayload(t, input))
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
			if saved.Child == nil {
				continue
			}
			t.Logf("waiting workflow checkpoint: %d bytes", process.State.Payload().Size())
			if saved.CurrentValue.Valid() {
				t.Fatal("waiting workflow retained the input already handed to its child")
			}
			if _, restoreErr := program.Definition().Restore(t.Context(), process.RestorePoint()); restoreErr != nil {
				t.Fatal("cannot restore the pending call", restoreErr)
			}
			saved.CurrentValue = mustPayload(t, input)
			duplicate, snapshotErr := saved.snapshot()
			if snapshotErr != nil {
				t.Fatal(snapshotErr)
			}
			point := process.RestorePoint()
			point.State = duplicate
			if _, restoreErr := program.Definition().Restore(t.Context(), point); !errors.Is(restoreErr, ErrInvalidExecutionState) {
				t.Fatal("restored a second copy of the handed-off input", restoreErr)
			}
			return
		}
	}
	t.Fatal("no checkpoint captured the pending call")
}
