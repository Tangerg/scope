package team

import (
	jsonv2 "encoding/json/v2"
	"errors"
	"testing"

	"github.com/Tangerg/scope/agent/internal/conformancetest"
	"github.com/Tangerg/scope/agent/internal/strategy/child"
	"github.com/Tangerg/scope/agent/run"
	"github.com/Tangerg/scope/agent/run/runtest"
)

func openTaskRecord(t testing.TB) (run.Definition, run.ExecutionState) {
	t.Helper()
	runtime, config := validationPrograms(t)
	definition := require(Compile[string, string](runtime.Build(), config)).Definition()
	worker := config.Workers[0].Program.Descriptor().Name()
	state := executionState{
		WorkingState: input("working"), TurnNumber: 1, ReportedEnds: new(uint64(0)),
		Tasks: []taskState{{Request: request("first", worker, "a"), Invocation: child.Open(run.ProcessID{})}},
	}
	return definition, require(run.NewExecutionState(executionStateKind, state))
}

func withoutTaskInvocation(t testing.TB, encoded run.ExecutionState) run.ExecutionState {
	t.Helper()
	var record map[string]any
	if err := jsonv2.Unmarshal(encoded.Payload().JSON(), &record); err != nil {
		t.Fatal(err)
	}
	delete(record["tasks"].([]any)[0].(map[string]any), "invocation")
	return require(run.NewExecutionState(executionStateKind, record))
}

// An absent member never reaches its type's decoder, so a task record without
// its invocation must still be refused.
func TestTeamRestoreRejectsATaskWithoutItsInvocation(t *testing.T) {
	definition, encoded := openTaskRecord(t)
	if _, err := definition.Restore(t.Context(), runtest.RestorePoint(input("initial"), encoded, testTurn(1).Process)); err != nil {
		t.Fatalf("valid task rejected: %v", err)
	}
	if _, err := definition.Restore(t.Context(), runtest.RestorePoint(input("initial"), withoutTaskInvocation(t, encoded), testTurn(1).Process)); !errors.Is(err, ErrInvalidExecutionState) {
		t.Fatalf("task without invocation admitted: %v", err)
	}
}

func FuzzTeamRestoreRoundTrip(f *testing.F) {
	definition, encoded := openTaskRecord(f)
	conformancetest.FuzzRestoreRoundTrip(f, definition, executionStateKind, runtest.RestorePoint(input("initial"), encoded, testTurn(1).Process), runtest.RestorePoint(input("initial"), withoutTaskInvocation(f, encoded), testTurn(1).Process))
}
