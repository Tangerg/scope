package workflow

import (
	"errors"
	"testing"

	"github.com/Tangerg/scope/agent/internal/conformancetest"
	"github.com/Tangerg/scope/agent/run"
)

func TestWorkflowRejectsUnrepresentableTypedContracts(t *testing.T) {
	child := mustProgram(t, mustDefinition(t, "child",
		mustTransform(t, "identity", func(input int) (int, error) { return input, nil }),
	), "typed-child")
	branches := []Branch{{ID: "branch", Child: run.ChildBinding{Program: child}}}
	for _, construct := range []func() (Stage, error){
		func() (Stage, error) {
			return Transform("bad_input", func(chan int) (int, error) { return 0, nil })
		},
		func() (Stage, error) {
			return Transform("bad_output", func(int) (chan int, error) { return nil, nil })
		},
		func() (Stage, error) {
			return Switch(SwitchConfig[chan int]{ID: "switch", Branches: []Branch{{ID: "case", Child: run.ChildBinding{Program: child}}}, Select: func(chan int) (string, error) { return "case", nil }})
		},
		func() (Stage, error) {
			return Fork(ForkConfig[chan int, int, int]{ID: "fork", Branches: branches, MaxConcurrency: 1, Reduce: func(chan int, []int) (int, error) { return 0, nil }})
		},
		func() (Stage, error) {
			return Fork(ForkConfig[int, chan int, int]{ID: "fork", Branches: branches, MaxConcurrency: 1, Reduce: func(int, []chan int) (int, error) { return 0, nil }})
		},
		func() (Stage, error) {
			return Fork(ForkConfig[int, int, chan int]{ID: "fork", Branches: branches, MaxConcurrency: 1, Reduce: func(int, []int) (chan int, error) { return nil, nil }})
		},
		func() (Stage, error) {
			return Map(MapConfig[chan int, int]{ID: "map", Child: run.ChildBinding{Program: child}, MaxConcurrency: 1, MaxItems: 1})
		},
		func() (Stage, error) {
			return Map(MapConfig[int, chan int]{ID: "map", Child: run.ChildBinding{Program: child}, MaxConcurrency: 1, MaxItems: 1})
		},
		func() (Stage, error) { return Attempt[chan int]("attempt", run.ChildBinding{Program: child}) },
		func() (Stage, error) { return Attempt[string]("attempt", run.ChildBinding{Program: child}) },
		func() (Stage, error) { return Attempt[int]("attempt", run.ChildBinding{}) },
		func() (Stage, error) {
			return Loop(LoopConfig[chan int]{ID: "loop", Body: run.ChildBinding{Program: child}, Until: func(chan int) (bool, error) { return false, nil }})
		},
	} {
		if stage, err := construct(); stage.Valid() || !errors.Is(err, ErrInvalidStage) {
			t.Fatalf("unrepresentable stage contract = %v, %v", stage, err)
		}
	}
}

func TestForkRequiresUnambiguousExactBranchBindings(t *testing.T) {
	child := mustProgram(t, mustDefinition(t, "child",
		mustTransform(t, "identity", func(input int) (int, error) { return input, nil }),
	), "branch-child")
	wrong := mustProgram(t, mustDefinition(t, "wrong",
		mustTransform(t, "identity", func(input string) (string, error) { return input, nil }),
	), "wrong-branch")
	for _, branches := range [][]Branch{
		{{ID: "missing"}},
		{{ID: "invalid name", Child: run.ChildBinding{Program: child}}},
		{{ID: "duplicate", Child: run.ChildBinding{Program: child}}, {ID: "duplicate", Child: run.ChildBinding{Program: child}}},
		{{ID: "wrong_contract", Child: run.ChildBinding{Program: wrong}}},
	} {
		stage, err := Fork(ForkConfig[int, int, int]{
			ID: "fork", Branches: branches, MaxConcurrency: 1,
			Reduce: func(int, []int) (int, error) { return 0, nil },
		})
		if stage.Valid() || !errors.Is(err, ErrInvalidStage) {
			t.Fatalf("ambiguous or incompatible branch contract = %v, %v", stage, err)
		}
	}
}

func TestWorkflowRejectsInvalidDefinitions(t *testing.T) {
	stage := mustTransform(t, "identity", func(value int) (int, error) { return value, nil })
	if definition, err := newDefinition(Config{Name: "invalid name", Description: "Run a ", Stages: []Stage{stage}}); definition != nil || !errors.Is(err, ErrInvalidConfig) {
		t.Fatalf("invalid definition identity = %v, %v", definition, err)
	}
	if _, err := Transform("Invalid ID", func(value int) (int, error) { return value, nil }); !errors.Is(err, ErrInvalidStage) {
		t.Fatalf("invalid Transform ID error = %v", err)
	}
	if _, err := Transform("nil", TransformFunc[int, int](nil)); !errors.Is(err, ErrInvalidStage) {
		t.Fatalf("nil Transform error = %v", err)
	}
}

func TestMapCompilesWithOnlyItsChildIdentity(t *testing.T) {
	child := mustProgram(t, mustDefinition(t, "child",
		mustTransform(t, "identity", func(input int) (int, error) { return input, nil }),
	), "typed-child")
	stage, err := Map(MapConfig[int, int]{ID: "items", Child: run.ChildBinding{Program: child}, MaxConcurrency: 1, MaxItems: 4})
	if err != nil {
		t.Fatal(err)
	}
	config := Config{Name: "map", Description: "Map a bound program.", Stages: []Stage{stage}}
	program, err := Compile[[]int, []int](conformancetest.Build, config)
	if err != nil || !program.Valid() {
		t.Fatalf("a declarative map requires no callback identity: %v", err)
	}
	config.Revision = "unbound callback"
	if _, err := Compile[[]int, []int](conformancetest.Build, config); !errors.Is(err, run.ErrInvalidProgram) {
		t.Fatalf("accepted an identity for a callback that does not exist: %v", err)
	}
}
