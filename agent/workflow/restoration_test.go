package workflow

import (
	"errors"
	"testing"

	"github.com/Tangerg/scope/agent/internal/conformancetest"
	"github.com/Tangerg/scope/agent/internal/strategy/child"
	"github.com/Tangerg/scope/agent/run"
	"github.com/Tangerg/scope/agent/run/runtest"
)

func TestEveryStageRestoresAtItsCommittedMessageBoundaries(t *testing.T) {
	compiler := conformancetest.Compiler(t)
	increment := mustTransform(t, "increment", func(value int) (int, error) { return value + 1, nil })
	leaf, err := Compile[int, int](compiler, Config{Name: "test.increment", Description: "Increment once.", Revision: "increment", Stages: []Stage{increment}})
	if err != nil {
		t.Fatal(err)
	}
	call, err := Call(CallConfig{ID: "call", Child: run.ChildBinding{Program: leaf.Erase()}})
	if err != nil {
		t.Fatal(err)
	}
	choose, err := Switch(SwitchConfig[int]{ID: "choose", Cases: []SwitchCase{{ID: "increment", Child: run.ChildBinding{Program: leaf.Erase()}}}, Select: func(int) (string, error) { return "increment", nil }})
	if err != nil {
		t.Fatal(err)
	}
	fork, err := Fork(ForkConfig[int, int, int]{ID: "fork", Branches: []ForkBranch{{ID: "a", Child: run.ChildBinding{Program: leaf.Erase()}}, {ID: "b", Child: run.ChildBinding{Program: leaf.Erase()}}, {ID: "c", Child: run.ChildBinding{Program: leaf.Erase()}}}, WindowSize: 2, Reduce: func(_ int, outputs []int) (int, error) {
		sum := 0
		for _, value := range outputs {
			sum += value
		}
		return sum, nil
	}})
	if err != nil {
		t.Fatal(err)
	}
	loop, err := Loop(LoopConfig[int]{ID: "loop", Body: run.ChildBinding{Program: leaf.Erase()}, MaxIterations: run.NewQuota(3), Predicate: func(value int) (bool, error) { return value >= 10, nil }})
	if err != nil {
		t.Fatal(err)
	}
	for _, row := range []struct {
		name     string
		stage    Stage
		expected int
	}{
		{"call", call, 3}, {"switch", choose, 3}, {"fork", fork, 9},
	} {
		t.Run(row.name, func(t *testing.T) {
			definition := mustDefinition(t, "test."+row.name, row.stage)
			result := conformancetest.Run(t, run.BindingConfig{Definition: definition, Children: definition.boundPrograms(), Revision: "graph", Configuration: definition.Topology()}, run.Config{}, mustPayload(t, 2))
			value, outputErr := result.Output()
			if outputErr != nil {
				t.Fatal(outputErr)
			}
			decoded, decodeErr := value.Decode[int]()
			if decodeErr != nil || decoded != row.expected {
				t.Fatal(decoded, decodeErr)
			}
		})
	}
	t.Run("loop", func(t *testing.T) {
		definition := mustDefinition(t, "test.loop", loop)
		result := conformancetest.Run(t, run.BindingConfig{Definition: definition, Children: definition.boundPrograms(), Revision: "loop", Configuration: definition.Topology()}, run.Config{}, mustPayload(t, 8))
		output, outputErr := result.Output()
		if outputErr != nil {
			t.Fatal(outputErr)
		}
		value, decodeErr := output.Decode[LoopResult[int]]()
		if decodeErr != nil || value.Value != 10 || value.Iterations != 2 || !value.Satisfied {
			t.Fatal(value, decodeErr)
		}
	})
	mapped, err := Map(MapConfig[int, int]{ID: "map", Child: run.ChildBinding{Program: leaf.Erase()}, MaxItems: 5, WindowSize: 2})
	if err != nil {
		t.Fatal(err)
	}
	t.Run("map", func(t *testing.T) {
		definition := mustDefinition(t, "test.map", mapped)
		result := conformancetest.Run(t, run.BindingConfig{Definition: definition, Children: definition.boundPrograms(), Configuration: definition.Topology()}, run.Config{}, mustPayload(t, []int{1, 2, 3}))
		output, outputErr := result.Output()
		if outputErr != nil {
			t.Fatal(outputErr)
		}
		values, decodeErr := output.Decode[[]int]()
		if decodeErr != nil || len(values) != 3 || values[0] != 2 || values[2] != 4 {
			t.Fatal(values, decodeErr)
		}
	})
}

func mustPayload(t testing.TB, value any) run.Payload {
	t.Helper()
	payload, err := run.EncodePayload(value)
	if err != nil {
		t.Fatal(err)
	}
	return payload
}

func TestRestoreRejectsUnownedAndContradictoryWorkflowProgress(t *testing.T) {
	leaf := mustProgram(t, mustDefinition(t, "test.leaf", mustTransform(t, "identity", func(value int) (int, error) { return value, nil })), "leaf")
	stage, err := Map(MapConfig[int, int]{ID: "map", Child: run.ChildBinding{Program: leaf}, MaxItems: 4, WindowSize: 2})
	if err != nil {
		t.Fatal(err)
	}
	next, err := Map(MapConfig[int, int]{ID: "next", Child: run.ChildBinding{Program: leaf}, MaxItems: 4, WindowSize: 2})
	if err != nil {
		t.Fatal(err)
	}
	definition := mustDefinition(t, "test.map", stage, next)
	invalid, err := run.ParsePayload([]byte(`{"stage_index":0,"fanout":{"window":[null]}}`))
	if err != nil {
		t.Fatal(err)
	}
	missing, err := run.NewExecutionState(executionStateKind, invalid)
	if err != nil {
		t.Fatal(err)
	}
	first := testTurn(1)
	one, two := mustPayload(t, []int{1}), mustPayload(t, []int{1, 2})
	if _, err := definition.Restore(t.Context(), runtest.RestorePoint(one, missing, first.Process)); !errors.Is(err, ErrInvalidExecutionState) {
		t.Fatal("restored a window with a missing invocation", err)
	}
	pending := func() *fanoutProgress { return &fanoutProgress{Window: child.Group{child.Open(run.ProcessID{})}} }
	produced := pending()
	produced.Input = one
	for name, state := range map[string]executionState{"first Stage": {Fanout: pending()}, "later Stage": {StageIndex: 1, Fanout: produced}} {
		encoded, err := state.snapshot()
		if err != nil {
			t.Fatal(err)
		}
		if _, err := definition.Restore(t.Context(), runtest.RestorePoint(one, encoded, first.Process)); err != nil {
			t.Fatalf("%s rejected its fan-out: %v", name, err)
		}
		unowned := runtest.RestorePoint(one, encoded, first.Process, first.EffectID(0).Position())
		if _, err := definition.Restore(t.Context(), unowned); !errors.Is(err, ErrInvalidExecutionState) {
			t.Fatalf("%s restored an Effect no Stage awaits: %v", name, err)
		}
	}
	misshapen := pending()
	misshapen.Input = mustPayload(t, "bad")
	for _, row := range []struct {
		name  string
		input run.Payload
		state executionState
	}{
		{"past graph", one, executionState{StageIndex: 2, Fanout: produced}},
		{"no child progress", one, executionState{}},
		{"later Stage without child progress", one, executionState{StageIndex: 1}},
		{"later Stage without its input", one, executionState{StageIndex: 1, Fanout: pending()}},
		{"later Stage with a misshapen input", one, executionState{StageIndex: 1, Fanout: misshapen}},
		{"first Stage repeats the process input", one, executionState{Fanout: produced}},
		{"single child on map", one, executionState{Child: &singleChild{Invocation: child.Open(run.ProcessID{})}}},
		{"single child beside fan-out", one, executionState{Child: &singleChild{Invocation: child.Open(run.ProcessID{})}, Fanout: pending()}},
		{"fanout wrong length", two, executionState{Fanout: pending()}},
		{"fanout beyond its source", one, executionState{Fanout: &fanoutProgress{Window: child.Group{child.Open(run.ProcessID{}), child.Open(run.ProcessID{})}}}},
		{"fanout invalid cursor", two, executionState{Fanout: &fanoutProgress{Completed: []run.Payload{mustPayload(t, 1)}, Window: child.Group{child.Open(run.ProcessID{})}}}},
		{"fanout without a window", one, executionState{Fanout: &fanoutProgress{}}},
		{"fanout finished still active", one, executionState{Fanout: &fanoutProgress{Completed: []run.Payload{mustPayload(t, 1)}, Window: child.Group{child.Open(run.ProcessID{})}}}},
	} {
		t.Run(row.name, func(t *testing.T) {
			state, err := row.state.snapshot()
			if err != nil {
				t.Fatal(err)
			}
			if _, err := definition.Restore(t.Context(), runtest.RestorePoint(row.input, state, first.Process)); !errors.Is(err, ErrInvalidExecutionState) {
				t.Fatalf("state admitted or unclassified: %v", err)
			}
		})
	}
}
