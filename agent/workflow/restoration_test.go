package workflow

import (
	jsonv2 "encoding/json/v2"
	"errors"
	"slices"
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

func TestRestoreAdmitsOnlyAStateSomeStepYields(t *testing.T) {
	leaf := run.ChildBinding{Program: mustProgram(t, mustDefinition(t, "test.leaf", mustTransform(t, "identity", func(value int) (int, error) { return value, nil })), "leaf")}
	mapped := func(id string) Stage {
		stage, err := Map(MapConfig[int, int]{ID: id, Child: leaf, MaxItems: 4, MaxConcurrency: 2})
		if err != nil {
			t.Fatal(err)
		}
		return stage
	}
	call, callErr := Call("call", leaf)
	choose, chooseErr := Switch(SwitchConfig[int]{ID: "choose", Branches: []Branch{{ID: "only", Child: leaf}}, Select: func(int) (string, error) { return "only", nil }})
	loop, loopErr := Loop(LoopConfig[int]{ID: "loop", Body: leaf, MaxIterations: run.NewQuota(3), Predicate: func(int) (bool, error) { return false, nil }})
	if err := errors.Join(callErr, chooseErr, loopErr); err != nil {
		t.Fatal(err)
	}
	maps := mustDefinition(t, "test.maps", mapped("first"), mapped("next"))
	calls := mustDefinition(t, "test.calls", call, choose, loop)

	open := child.Open(run.ProcessID{})
	done, misshapen := child.Exited(mustTermination(t, `{"output":1}`)), child.Exited(mustTermination(t, `{"output":"bad"}`))
	failed := child.Exited(mustTermination(t, `{"failure":{"kind":"external","code":"test.child.failed","message":"child failed"}}`))
	canceled := child.Exited(mustTermination(t, `{"cause":"parent_cancellation","reason":"parent stopped"}`))
	failure, err := run.NewFailure(run.FailureKindExternal, "test.child.refused", "child refused")
	if err != nil {
		t.Fatal(err)
	}
	rejected := child.Rejected(failure)
	items := func(count int) run.Payload { return mustPayload(t, make([]int, count)) }
	one := mustPayload(t, 1)
	children := child.NewGroup

	for _, row := range []struct {
		name       string
		definition *definition
		input      run.Payload
		state      executionState
		admitted   bool
	}{
		{"both slots filled", maps, items(3), executionState{Children: children(open, open)}, true},
		{"a slot refilled", maps, items(3), executionState{Children: children(open, done, open)}, true},
		{"the last member running", maps, items(3), executionState{Children: children(done, done, open)}, true},
		{"draining a failure", maps, items(3), executionState{Children: children(failed, open)}, true},
		{"draining a cancellation", maps, items(3), executionState{Children: children(open, canceled)}, true},
		{"draining a rejection", maps, items(3), executionState{Children: children(open, rejected)}, true},
		{"later Stage", maps, items(1), executionState{StageIndex: 1, Input: items(2), Children: children(open, open)}, true},
		{"past the graph", maps, items(1), executionState{StageIndex: 2, Input: items(1), Children: children(open)}, false},
		{"nothing started", maps, items(1), executionState{}, false},
		{"every child answered", maps, items(1), executionState{Children: children(done)}, false},
		{"a failure already drained", maps, items(2), executionState{Children: children(done, failed)}, false},
		{"more children than members", maps, items(1), executionState{Children: children(open, open)}, false},
		{"more running than allowed", maps, items(3), executionState{Children: children(open, open, open)}, false},
		{"a free slot", maps, items(3), executionState{Children: children(done, open)}, false},
		{"an output outside its contract", maps, items(2), executionState{Children: children(misshapen, open)}, false},
		{"an input past the limit", maps, items(5), executionState{Children: children(open, open)}, false},
		{"later Stage without its input", maps, items(1), executionState{StageIndex: 1, Children: children(open)}, false},
		{"later Stage with a misshapen input", maps, items(1), executionState{StageIndex: 1, Input: one, Children: children(open)}, false},
		{"first Stage repeats the process input", maps, items(1), executionState{Input: items(1), Children: children(open)}, false},
		{"a Map placed at an iteration", maps, items(1), executionState{At: cursor{Iteration: 1}, Children: children(open)}, false},

		{"call", calls, one, executionState{Children: children(open)}, true},
		{"call placed at a branch", calls, one, executionState{At: cursor{Branch: "only"}, Children: children(open)}, false},
		{"selected branch", calls, one, executionState{StageIndex: 1, At: cursor{Branch: "only"}, Children: children(open)}, true},
		{"branch input its child already owns", calls, one, executionState{StageIndex: 1, Input: one, At: cursor{Branch: "only"}, Children: children(open)}, false},
		{"no branch", calls, one, executionState{StageIndex: 1, Children: children(open)}, false},
		{"undeclared branch", calls, one, executionState{StageIndex: 1, At: cursor{Branch: "other"}, Children: children(open)}, false},
		{"branch placed at an iteration", calls, one, executionState{StageIndex: 1, At: cursor{Branch: "only", Iteration: 1}, Children: children(open)}, false},
		{"last iteration", calls, one, executionState{StageIndex: 2, At: cursor{Iteration: 3}, Children: children(open)}, true},
		{"no iteration", calls, one, executionState{StageIndex: 2, Children: children(open)}, false},
		{"iteration past the limit", calls, one, executionState{StageIndex: 2, At: cursor{Iteration: 4}, Children: children(open)}, false},
		{"iteration placed at a branch", calls, one, executionState{StageIndex: 2, At: cursor{Branch: "only", Iteration: 1}, Children: children(open)}, false},
	} {
		t.Run(row.name, func(t *testing.T) {
			state, err := run.NewExecutionState(executionStateKind, row.state)
			if err != nil {
				t.Fatal(err)
			}
			turn := testTurn(1)
			_, err = row.definition.Restore(t.Context(), runtest.RestorePoint(row.input, state, turn.Process))
			if row.admitted && err != nil || !row.admitted && !errors.Is(err, ErrInvalidExecutionState) {
				t.Fatalf("admitted = %t, error = %v", err == nil, err)
			}
			unowned := runtest.RestorePoint(row.input, state, turn.Process, turn.EffectID(0).Position())
			if _, err := row.definition.Restore(t.Context(), unowned); !errors.Is(err, ErrInvalidExecutionState) {
				t.Fatalf("restored an Effect no Stage awaits: %v", err)
			}
		})
	}
}

func mustTermination(t *testing.T, wire string) run.Termination {
	t.Helper()
	var termination run.Termination
	if err := jsonv2.Unmarshal([]byte(wire), &termination); err != nil {
		t.Fatal(err)
	}
	return termination
}

// Every Step below runs on an execution restored from the previous one, so the
// same table holds a batch's scheduling and its recovery.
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
	type answer struct {
		member  int
		outcome string
	}
	refused := func(code string) string {
		return `{"failure":{"kind":"external","code":"` + code + `","message":"refused"}}`
	}
	for _, kind := range []struct {
		stage Stage
		input run.Payload
		ids   []string
	}{
		{mapped, mustPayload(t, []int{7, 8, 9}), []string{"0", "1", "2"}},
		{forked, mustPayload(t, 7), []string{"a", "b", "c"}},
	} {
		for _, row := range []struct {
			name   string
			turns  [][]answer
			starts []int
			code   string
		}{
			{"every child completes", [][]answer{{{1, `{"output":2}`}}, {{2, `{"output":3}`}, {0, `{"output":1}`}}}, []int{1}, ""},
			{"two slots free at once", [][]answer{{{1, `{"output":2}`}, {0, `{"output":1}`}}, {{2, `{"output":3}`}}}, []int{1}, ""},
			{"the earliest declared failure wins", [][]answer{{{1, refused("test.second")}}, {{0, refused("test.first")}}}, []int{0}, "test.first"},
			{"a running child still finishes", [][]answer{{{0, refused("test.first")}}, {{1, `{"output":2}`}}}, []int{0}, "test.first"},
			{"a child ended by a control", [][]answer{{{0, `{"cause":"parent_cancellation","reason":"stopped"}`}, {1, `{"output":2}`}}}, nil, "workflow.child.not_completed"},
		} {
			t.Run(string(kind.stage.shape.Kind)+"/"+row.name, func(t *testing.T) {
				definition := mustDefinition(t, "test.batch", kind.stage)
				execution, err := definition.Start(kind.input)
				if err != nil {
					t.Fatal(err)
				}
				transition, err := execution.Step(t.Context(), testTurn(1))
				if err != nil || transition.EffectCount() != 2 {
					t.Fatalf("started %d children, %v", transition.EffectCount(), err)
				}
				for index, answers := range row.turns {
					state, snapshotErr := execution.Snapshot()
					if snapshotErr != nil {
						t.Fatal(snapshotErr)
					}
					turn := testTurn(uint64(index) + 2)
					if execution, err = definition.Restore(t.Context(), runtest.RestorePoint(kind.input, state, turn.Process)); err != nil {
						t.Fatal(err)
					}
					var messages []run.Message
					for _, answer := range answers {
						key, keyErr := kind.stage.childKey(member{id: kind.ids[answer.member]})
						process, childErr := turn.Process.Child(key)
						if joined := errors.Join(keyErr, childErr); joined != nil {
							t.Fatal(joined)
						}
						messages = append(messages, run.Exit{Child: process, Termination: mustTermination(t, answer.outcome)})
					}
					if turn.Messages, err = run.NewInbox(messages...); err != nil {
						t.Fatal(err)
					}
					if transition, err = execution.Step(t.Context(), turn); err != nil {
						t.Fatal(err)
					}
					if index < len(row.starts) && (transition.Kind() != run.TransitionKindYield || transition.EffectCount() != row.starts[index]) {
						t.Fatalf("turn %d is %s and started %d children", index, transition.Kind(), transition.EffectCount())
					}
				}
				if failure, failed := transition.Failure(); failed || row.code != "" {
					if failure.Code() != row.code {
						t.Fatalf("failure = %v, want %s", failure, row.code)
					}
					return
				}
				output, completed := transition.Output()
				if !completed || !output.Equal(mustPayload(t, []int{1, 2, 3})) {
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
		if turn.Messages, err = run.NewInbox(run.Exit{Child: stranger, Termination: mustTermination(t, `{"output":1}`)}); err != nil {
			t.Fatal(err)
		}
		if transition, err := execution.Step(t.Context(), turn); !errors.Is(err, ErrInvalidProtocol) || transition.Valid() {
			t.Fatalf("Step %d accepted another child's exit: %v", step, err)
		}
	}
}
