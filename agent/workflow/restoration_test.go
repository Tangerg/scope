package workflow

import (
	jsonv2 "encoding/json/v2"
	"errors"
	"slices"
	"testing"

	"github.com/Tangerg/scope/agent/internal/conformancetest"
	"github.com/Tangerg/scope/agent/run"
)

func TestEveryStageRestoresAtItsCommittedMessageBoundaries(t *testing.T) {
	increment := mustTransform(t, "increment", func(value int) (int, error) { return value + 1, nil })
	leaf, err := Compile[int, int](conformancetest.Build, Config{Name: "test.increment", Description: "Increment once.", Revision: "increment", Stages: []Stage{increment}})
	if err != nil {
		t.Fatal(err)
	}
	call, err := Call("call", run.ChildBinding{Program: leaf.Erase()})
	if err != nil {
		t.Fatal(err)
	}
	choose, err := Switch(SwitchConfig[int]{ID: "choose", Branches: []Branch{{ID: "increment", Child: run.ChildBinding{Program: leaf.Erase()}}}, Select: func(int) (string, error) { return "increment", nil }})
	if err != nil {
		t.Fatal(err)
	}
	fork, err := Fork(ForkConfig[int, int, int]{ID: "fork", Branches: []Branch{{ID: "a", Child: run.ChildBinding{Program: leaf.Erase()}}, {ID: "b", Child: run.ChildBinding{Program: leaf.Erase()}}, {ID: "c", Child: run.ChildBinding{Program: leaf.Erase()}}}, MaxConcurrency: 2, Reduce: func(_ int, outputs []int) (int, error) {
		sum := 0
		for _, value := range outputs {
			sum += value
		}
		return sum, nil
	}})
	if err != nil {
		t.Fatal(err)
	}
	loop, err := Loop(LoopConfig[int]{ID: "loop", Body: run.ChildBinding{Program: leaf.Erase()}, MaxIterations: run.NewQuota(3), Until: func(value int) (bool, error) { return value >= 10, nil }})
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
	mapped, err := Map(MapConfig[int, int]{ID: "map", Child: run.ChildBinding{Program: leaf.Erase()}, MaxItems: 5, MaxConcurrency: 2})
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

func mustTermination(t testing.TB, wire string) run.Termination {
	t.Helper()
	var termination run.Termination
	if err := jsonv2.Unmarshal([]byte(wire), &termination); err != nil {
		t.Fatal(err)
	}
	return termination
}

func TestBatchRefillsUntilAChildEndsWithoutAnOutput(t *testing.T) {
	leaf := run.ChildBinding{Program: mustProgram(t, mustDefinition(t, "test.leaf", mustTransform(t, "identity", func(value int) (int, error) { return value, nil })), "leaf")}
	mapped, mapErr := Map(MapConfig[int, int]{ID: "work", Child: leaf, MaxItems: 3, MaxConcurrency: 2})
	forked, forkErr := Fork(ForkConfig[int, int, []int]{
		ID: "work", MaxConcurrency: 2, Branches: []Branch{{ID: "a", Child: leaf}, {ID: "b", Child: leaf}, {ID: "c", Child: leaf}},
		Reduce: func(_ int, outputs []int) ([]int, error) { return slices.Clone(outputs), nil },
	})
	if err := errors.Join(mapErr, forkErr); err != nil {
		t.Fatal(err)
	}
	for _, kind := range []struct {
		stage   Stage
		input   run.Payload
		a, b, c string
	}{
		{mapped, mustPayload(t, []int{7, 8, 9}), "0", "1", "2"},
		{forked, mustPayload(t, 7), "a", "b", "c"},
	} {
		a, b, c := kind.a, kind.b, kind.c
		for _, row := range []struct {
			name    string
			answers [][]answer
			starts  []int
			code    string
		}{
			{"every child completes", [][]answer{{{b, `{"output":2}`}}, {{c, `{"output":3}`}, {a, `{"output":1}`}}}, []int{2, 1, 0}, ""},
			{"two slots free at once", [][]answer{{{b, `{"output":2}`}, {a, `{"output":1}`}}, {{c, `{"output":3}`}}}, []int{2, 1, 0}, ""},
			{"the earliest declared failure wins", [][]answer{{{b, refused("test.second")}}, {{a, refused("test.first")}}}, []int{2, 0, 0}, "test.first"},
			{"a running child still finishes", [][]answer{{{a, refused("test.first")}}, {{b, `{"output":2}`}}}, []int{2, 0, 0}, "test.first"},
			{"a child ended by a control", [][]answer{{{a, `{"cause":"parent_cancellation","reason":"stopped"}`}, {b, `{"output":2}`}}}, []int{2, 0}, "workflow.child.not_completed"},
		} {
			t.Run(string(kind.stage.shape.Kind)+"/"+row.name, func(t *testing.T) {
				decided := stepThrough(t, kind.stage, kind.input, row.answers...)
				var starts []int
				for _, transition := range decided {
					starts = append(starts, transition.EffectCount())
				}
				if !slices.Equal(starts, row.starts) {
					t.Fatalf("started %v children, want %v", starts, row.starts)
				}
				last := decided[len(decided)-1]
				if failure, _ := last.Failure(); failure.Code() != row.code {
					t.Fatalf("failure = %v, want %q", failure, row.code)
				}
				if output, _ := last.Output(); row.code == "" && !output.Equal(mustPayload(t, []int{1, 2, 3})) {
					t.Fatalf("output = %s", output.JSON())
				}
			})
		}
	}
}

func TestStepAcceptsOnlyTheAnswersItAwaits(t *testing.T) {
	leaf := run.ChildBinding{Program: mustProgram(t, mustDefinition(t, "test.leaf", mustTransform(t, "identity", func(value int) (int, error) { return value, nil })), "leaf")}
	stage, err := Call("call", leaf)
	if err != nil {
		t.Fatal(err)
	}
	definition := mustDefinition(t, "test.call", stage)
	sibling, err := run.ParseChildKey("sibling")
	if err != nil {
		t.Fatal(err)
	}
	stranger, err := testTurn(1).Process.Child(sibling)
	if err != nil {
		t.Fatal(err)
	}
	for _, unasked := range []run.Message{
		run.Exit{Child: stranger, Termination: mustTermination(t, `{"output":1}`)},
		run.Completion{Effect: testTurn(1).EffectID(0), Outcome: mustSettlement(t)},
	} {
		for _, step := range []uint64{1, 2} {
			execution, err := definition.Start(mustPayload(t, 1))
			if err != nil {
				t.Fatal(err)
			}
			if step > 1 {
				if _, err = execution.Step(t.Context(), testTurn(1)); err != nil {
					t.Fatal(err)
				}
			}
			turn := testTurn(step)
			if turn.Inbox, err = run.NewInbox(unasked); err != nil {
				t.Fatal(err)
			}
			if transition, err := execution.Step(t.Context(), turn); !errors.Is(err, ErrInvalidProtocol) || transition.Valid() {
				t.Fatalf("Step %d accepted %T it did not ask for: %v", step, unasked, err)
			}
		}
	}
}
