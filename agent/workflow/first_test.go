package workflow

import (
	"context"
	"errors"
	"slices"
	"testing"

	"github.com/Tangerg/scope/agent/internal/conformancetest"
	"github.com/Tangerg/scope/agent/internal/strategy/child"
	"github.com/Tangerg/scope/agent/run"
	"github.com/Tangerg/scope/agent/run/runtest"
)

func mustFirst(t testing.TB, id string, maxConcurrency uint32, programs ...run.Program[run.Payload, run.Payload]) Stage {
	t.Helper()
	config := FirstConfig{ID: id, MaxConcurrency: maxConcurrency}
	for index, program := range programs {
		config.Branches = append(config.Branches, Branch{ID: string(rune('a' + index)), Child: run.ChildBinding{Program: program}})
	}
	stage, err := First(config)
	if err != nil {
		t.Fatal(err)
	}
	return stage
}

func TestFirstRunsBranchesUntilOneCompletes(t *testing.T) {
	leaf := leafProgram(t, "increment", increment)
	const stopped = `{"cause":"parent_cancellation","reason":"` + reasonBranchLost + `"}`
	for _, row := range []struct {
		name           string
		maxConcurrency uint32
		answers        [][]answer
		starts         []int
		cancels        []int
		output         int
		code           string
	}{
		{"the first branch completes alone", 1, [][]answer{{{"a", `{"output":1}`}}}, []int{1, 0}, []int{0, 0}, 1, ""},
		{"each branch is the fallback of the one before", 1, [][]answer{{{"a", refused("test.a")}}, {{"b", stopped}}, {{"c", `{"output":3}`}}}, []int{1, 1, 1, 0}, []int{0, 0, 0, 0}, 3, ""},
		{"a failure frees a slot", 2, [][]answer{{{"b", refused("test.b")}}, {{"c", `{"output":3}`}}, {{"a", stopped}}}, []int{2, 1, 0, 0}, []int{0, 0, 1, 0}, 3, ""},
		{"a later branch wins", 2, [][]answer{{{"b", `{"output":2}`}}, {{"a", stopped}}}, []int{2, 0, 0}, []int{0, 1, 0}, 2, ""},
		{"a completion after the winner is discarded", 3, [][]answer{{{"c", `{"output":3}`}}, {{"a", `{"output":1}`}}, {{"b", refused("test.b")}}}, []int{3, 0, 0, 0}, []int{0, 2, 0, 0}, 3, ""},
		{"completions that arrive together", 3, [][]answer{{{"b", `{"output":2}`}, {"a", `{"output":1}`}, {"c", stopped}}}, []int{3, 0}, []int{0, 0}, 2, ""},
		{"no branch completes", 2, [][]answer{{{"b", refused("test.b")}}, {{"c", refused("test.c")}}, {{"a", refused("test.a")}}}, []int{2, 1, 0, 0}, []int{0, 0, 0, 0}, 0, "test.a"},
	} {
		t.Run(row.name, func(t *testing.T) {
			decided := stepThrough(t, mustFirst(t, "first", row.maxConcurrency, leaf, leaf, leaf), mustPayload(t, 0), row.answers...)
			var starts, cancels []int
			for _, transition := range decided {
				started := 0
				for _, effect := range transition.Effects() {
					if _, start := effect.ChildStart(); start {
						started++
					}
				}
				starts, cancels = append(starts, started), append(cancels, transition.EffectCount()-started)
			}
			if !slices.Equal(starts, row.starts) || !slices.Equal(cancels, row.cancels) {
				t.Fatalf("started %v and canceled %v, want %v and %v", starts, cancels, row.starts, row.cancels)
			}
			last := decided[len(decided)-1]
			if failure, _ := last.Failure(); failure.Code() != row.code {
				t.Fatalf("failure = %v, want %q", failure, row.code)
			}
			if output, _ := last.Output(); row.code == "" && !output.Equal(mustPayload(t, row.output)) {
				t.Fatalf("output = %s, want %d", output.JSON(), row.output)
			}
		})
	}
}

func TestFirstEndsItsLosersBeforeTheNextStage(t *testing.T) {
	runtime := conformancetest.Runtime(t, run.Config{CheckpointInterval: 1})
	leaf, hour := leafProgram(t, "increment", increment), hourProgram(t)
	race, again := mustFirst(t, "race", 2, hour, leaf), mustFirst(t, "again", 2, leaf, hour)
	program, err := Compile[int, int](runtime.Build(), Config{Name: "test.races", Description: "Race twice.", Stages: []Stage{race, again}})
	if err != nil {
		t.Fatal(err)
	}
	result, err := runtest.RunToExit(t.Context(), runtime, program.Erase(), mustPayload(t, 1))
	if err != nil || decodeCompleted[int](t, result) != 3 {
		t.Fatal(result.Termination(), err)
	}
	log, err := runtime.History(t.Context(), result.ProcessID())
	if err != nil {
		t.Fatal(err)
	}
	running, canceled := 0, 0
	for _, entry := range log.Entries {
		switch record := entry.Record.(type) {
		case run.Spawned:
			if running++; running > 2 {
				t.Fatal("a Stage started before the losers of the one before it ended")
			}
		case run.Exited:
			running--
			if record.Termination.Status() == run.StatusCanceled {
				canceled++
			}
		}
	}
	if canceled != 2 {
		t.Fatalf("%d losers were canceled", canceled)
	}
	if err := runtime.VerifyRecovery(t.Context(), program, log); err != nil {
		t.Fatal(err)
	}
}

func TestFirstTriesTheNextBranchWhenOneCannotStart(t *testing.T) {
	config := run.Config{ProcessAdmitter: run.ProcessAdmitterFunc(func(_ context.Context, admission run.ProcessAdmission) error {
		if admission.ProgramRef().Name() == "test.refused" {
			return errors.New("no room")
		}
		return nil
	})}
	definition := mustDefinition(t, "test.fallback", mustFirst(t, "first", 1, leafProgram(t, "refused", increment), leafProgram(t, "increment", increment)))
	result := conformancetest.Run(t, run.BindingConfig{Definition: definition, Children: definition.boundPrograms(), Configuration: definition.Topology()}, config, mustPayload(t, 1))
	if output := decodeCompleted[int](t, result); output != 2 {
		t.Fatalf("output = %d", output)
	}
}

func TestRestoreAdmitsOnlyAWinnerThatWon(t *testing.T) {
	leaf := leafProgram(t, "increment", increment)
	race := mustDefinition(t, "test.race", mustFirst(t, "race", 2, leaf, leaf, leaf))
	fork, err := Fork(ForkConfig[int, int, int]{
		ID: "fork", MaxConcurrency: 2, Reduce: func(int, []int) (int, error) { return 0, nil },
		Branches: []Branch{{ID: "a", Child: run.ChildBinding{Program: leaf}}, {ID: "b", Child: run.ChildBinding{Program: leaf}}},
	})
	if err != nil {
		t.Fatal(err)
	}
	every := mustDefinition(t, "test.fork", fork)
	open, done, misshapen := child.Unbound(), child.Exited(mustTermination(t, `{"output":1}`)), child.Exited(mustTermination(t, `{"output":"bad"}`))
	failed := child.Exited(mustTermination(t, refused("test.failed")))
	canceling := testTurn(2).EffectID(0).Position()
	children, winner := child.NewGroup, func(position uint32) *uint32 { return &position }
	for _, row := range []struct {
		name       string
		definition *definition
		state      executionState
		effects    []run.EffectPosition
		admitted   bool
	}{
		{"racing", race, executionState{Children: children(open, open)}, nil, true},
		{"a failed branch replaced", race, executionState{Children: children(failed, open, open)}, nil, true},
		{"canceling the losers", race, executionState{Winner: winner(1), Children: children(open, done)}, []run.EffectPosition{canceling}, true},
		{"waiting for the losers", race, executionState{Winner: winner(0), Children: children(done, failed, open)}, nil, true},
		{"a loser that completed too", race, executionState{Winner: winner(1), Children: children(done, done, open)}, nil, true},
		{"a free slot", race, executionState{Children: children(failed, open)}, nil, false},
		{"a completion that did not win", race, executionState{Children: children(done, open, open)}, nil, false},
		{"a winner that never started", race, executionState{Winner: winner(2), Children: children(done, open)}, nil, false},
		{"a winner still running", race, executionState{Winner: winner(1), Children: children(done, open)}, nil, false},
		{"a winner that failed", race, executionState{Winner: winner(0), Children: children(failed, done, open)}, nil, false},
		{"a winner outside its contract", race, executionState{Winner: winner(0), Children: children(misshapen, open)}, nil, false},
		{"a winner with nothing left to end", race, executionState{Winner: winner(0), Children: children(done)}, nil, false},
		{"a cancellation without a winner", race, executionState{Children: children(open, open)}, []run.EffectPosition{canceling}, false},
		{"a winner of a Stage that needs every output", every, executionState{Winner: winner(0), Children: children(done, open)}, nil, false},
	} {
		t.Run(row.name, func(t *testing.T) {
			state, err := run.NewExecutionState(executionStateKind, row.state)
			if err != nil {
				t.Fatal(err)
			}
			point := runtest.RestorePoint(mustPayload(t, 0), state, testTurn(1).Process, row.effects...)
			if _, err = row.definition.Restore(t.Context(), point); row.admitted && err != nil || !row.admitted && !errors.Is(err, ErrInvalidExecutionState) {
				t.Fatalf("admitted = %t, error = %v", err == nil, err)
			}
		})
	}
}

func TestFirstRequiresInterchangeableBranches(t *testing.T) {
	leaf := leafProgram(t, "increment", increment)
	other := mustProgram(t, mustDefinition(t, "test.text", mustTransform(t, "work", func(value int) (string, error) { return "", nil })), "text")
	branch := Branch{ID: "a", Child: run.ChildBinding{Program: leaf}}
	for name, config := range map[string]FirstConfig{
		"no branch":           {ID: "first", MaxConcurrency: 1},
		"no program":          {ID: "first", MaxConcurrency: 1, Branches: []Branch{{ID: "a"}}},
		"no concurrency":      {ID: "first", Branches: []Branch{branch}},
		"idle concurrency":    {ID: "first", MaxConcurrency: 2, Branches: []Branch{branch}},
		"invalid ID":          {ID: "First!", MaxConcurrency: 1, Branches: []Branch{branch}},
		"duplicate branch":    {ID: "first", MaxConcurrency: 1, Branches: []Branch{branch, branch}},
		"another output port": {ID: "first", MaxConcurrency: 1, Branches: []Branch{branch, {ID: "b", Child: run.ChildBinding{Program: other}}}},
	} {
		if stage, err := First(config); stage.Valid() || !errors.Is(err, ErrInvalidStage) {
			t.Errorf("%s: %v", name, err)
		}
	}
}
