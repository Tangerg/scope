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

func pendingTaskRecord(t testing.TB) (run.Definition, run.ExecutionState) {
	t.Helper()
	runtime, config := validationPrograms(t)
	definition := require(Compile[string, string](runtime.Compiler(), config)).Definition()
	worker := config.Workers[0].Program.Descriptor().Name()
	state := executionState{
		WorkingState: input("working"), TurnNumber: 1, Launched: 1,
		Tasks: []taskState{{Request: request("first", worker, "a"), Invocation: child.Pending()}},
	}
	return definition, require(run.NewExecutionState(stateKind, state))
}

func withoutTaskInvocation(t testing.TB, encoded run.ExecutionState) run.ExecutionState {
	t.Helper()
	var record map[string]any
	if err := jsonv2.Unmarshal(encoded.Payload().JSON(), &record); err != nil {
		t.Fatal(err)
	}
	delete(record["tasks"].([]any)[0].(map[string]any), "invocation")
	return require(run.NewExecutionState(stateKind, record))
}

// An absent member never reaches its type's decoder, so a task record without
// its invocation must still be refused.
func TestTeamRestoreRejectsATaskWithoutItsInvocation(t *testing.T) {
	definition, encoded := pendingTaskRecord(t)
	if _, err := definition.Restore(t.Context(), runtest.RestorePoint(input("initial"), encoded, testTurn(1).Process, testTurn(1).EffectID(0).Position())); err != nil {
		t.Fatalf("valid task rejected: %v", err)
	}
	if _, err := definition.Restore(t.Context(), runtest.RestorePoint(input("initial"), withoutTaskInvocation(t, encoded), testTurn(1).Process, testTurn(1).EffectID(0).Position())); !errors.Is(err, ErrInvalidExecutionState) {
		t.Fatalf("task without invocation admitted: %v", err)
	}
}

func FuzzTeamRestoreRoundTrip(f *testing.F) {
	definition, encoded := pendingTaskRecord(f)
	conformancetest.FuzzRestoreRoundTrip(f, definition, stateKind, runtest.RestorePoint(input("initial"), encoded, testTurn(1).Process, testTurn(1).EffectID(0).Position()), runtest.RestorePoint(input("initial"), withoutTaskInvocation(f, encoded), testTurn(1).Process, testTurn(1).EffectID(0).Position()))
}
