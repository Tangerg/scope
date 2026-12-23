package workflow

import (
	"bytes"
	"context"
	"encoding/json/jsontext"
	jsonv2 "encoding/json/v2"
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/Tangerg/scope/agent/internal/conformancetest"
	"github.com/Tangerg/scope/agent/run"
	"github.com/Tangerg/scope/agent/run/runtest"
)

func TestMapUsesManagedChildrenAndPreservesItemOrder(t *testing.T) {
	child := mustProgram(t, mustDefinition(t, "test.map_child",
		mustTransform(t, "double", func(input forkInput) (numberOutput, error) {
			return numberOutput{Value: input.Value * 2}, nil
		}),
	), "map-child")
	stage, err := Map(MapConfig[forkInput, numberOutput]{
		ID: "items", Child: run.ChildBinding{Program: child, Budget: mustBudget(t)},
		MaxConcurrency: 2, MaxItems: 3,
	})
	if err != nil {
		t.Fatal(err)
	}
	if !stage.Valid() {
		t.Fatalf("Map Stage = %#v", stage)
	}
	program := mustProgram(t, mustDefinition(t, "test.map", stage), "map")
	runtime, err := run.New(t.Context(), run.Config{Build: conformancetest.Build, Store: run.NewMemoryStore()})
	if err != nil {
		t.Fatal(err)
	}
	input, _ := run.EncodePayload([]forkInput{{Value: 3}, {Value: 1}, {Value: 2}})
	result, err := runtest.RunToExit(context.Background(), runtime, program, input)
	if err != nil {
		t.Fatal(err)
	}
	output := decodeCompleted[[]numberOutput](t, result)
	if !slices.Equal(output, []numberOutput{{Value: 6}, {Value: 2}, {Value: 4}}) {
		t.Fatalf("Map output = %#v", output)
	}
	if err := runtime.Close(context.WithoutCancel(t.Context())); err != nil {
		t.Fatal(err)
	}
}

func TestMapOfNothingIsAnEmptyArray(t *testing.T) {
	child := mustProgram(t, mustDefinition(t, "test.empty_map_child",
		mustTransform(t, "identity", func(input forkInput) (numberOutput, error) {
			return numberOutput(input), nil
		}),
	), "empty-map-child")
	stage, err := Map(MapConfig[forkInput, numberOutput]{
		ID: "items", Child: run.ChildBinding{Program: child, Budget: mustBudget(t)},
		MaxConcurrency: 1, MaxItems: 4,
	})
	if err != nil {
		t.Fatal(err)
	}
	program := mustProgram(t, mustDefinition(t, "test.empty_map", stage), "empty-map")
	runtime, _ := run.New(t.Context(), run.Config{Build: conformancetest.Build, Store: run.NewMemoryStore()})
	input, _ := run.EncodePayload([]forkInput{})
	result, err := runtest.RunToExit(context.Background(), runtime, program, input)
	if err != nil {
		t.Fatal(err)
	}
	output := decodeCompleted[[]numberOutput](t, result)
	if output == nil || len(output) != 0 {
		t.Fatalf("empty Map output = %#v", output)
	}
	if err := runtime.Close(context.WithoutCancel(t.Context())); err != nil {
		t.Fatal(err)
	}
}

func TestMapRejectsInputAboveMaxItemsBeforeStartingChildren(t *testing.T) {
	child := mustProgram(t, mustDefinition(t, "test.limited_map_child",
		mustTransform(t, "identity", func(input forkInput) (numberOutput, error) {
			return numberOutput(input), nil
		}),
	), "limited-map-child")
	stage, err := Map(MapConfig[forkInput, numberOutput]{
		ID: "items", Child: run.ChildBinding{Program: child, Budget: mustBudget(t)},
		MaxConcurrency: 2, MaxItems: 2,
	})
	if err != nil {
		t.Fatal(err)
	}
	program := mustProgram(t, mustDefinition(t, "test.limited_map", stage), "limited-map")
	runtime, _ := run.New(t.Context(), run.Config{Build: conformancetest.Build, Store: run.NewMemoryStore()})
	input, _ := run.EncodePayload([]forkInput{{Value: 1}, {Value: 2}, {Value: 3}})
	result, err := runtest.RunToExit(context.Background(), runtime, program, input)
	if err != nil {
		t.Fatal(err)
	}
	failure, present := result.Termination().Failure()
	if result.Termination().Status() != run.StatusFailed || !present || failure.Classification() != ErrItemLimitExceeded.Classification() {
		t.Fatalf("Map termination = %#v", result.Termination())
	}
	if err := runtime.Close(context.WithoutCancel(t.Context())); err != nil {
		t.Fatal(err)
	}
}

func TestMapRequiresExplicitLimitsAndMatchingChildContract(t *testing.T) {
	child := mustProgram(t, mustDefinition(t, "test.valid_map_child",
		mustTransform(t, "identity", func(input forkInput) (numberOutput, error) {
			return numberOutput(input), nil
		}),
	), "valid-map-child")
	wrong := mustProgram(t, mustDefinition(t, "test.wrong_map_child",
		mustTransform(t, "wrong", func(textValue) (numberOutput, error) {
			return numberOutput{}, nil
		}),
	), "wrong-map-child")
	valid := MapConfig[forkInput, numberOutput]{
		ID: "items", Child: run.ChildBinding{Budget: mustBudget(t)},
	}
	for name, config := range map[string]MapConfig[forkInput, numberOutput]{
		"zero concurrency": {ID: valid.ID, Child: run.ChildBinding{Program: child, Budget: valid.Child.Budget}, MaxItems: 2},
		"zero max items":   {ID: valid.ID, Child: run.ChildBinding{Program: child, Budget: valid.Child.Budget}, MaxConcurrency: 1},
		"idle concurrency": {
			ID: valid.ID, Child: run.ChildBinding{Program: child, Budget: valid.Child.Budget}, MaxConcurrency: 3, MaxItems: 2,
		},
		"schema mismatch": {
			ID: valid.ID, Child: run.ChildBinding{Program: wrong, Budget: valid.Child.Budget}, MaxConcurrency: 1, MaxItems: 2,
		},
	} {
		t.Run(name, func(t *testing.T) {
			if _, err := Map(config); !errors.Is(err, ErrInvalidStage) {
				t.Fatalf("Map error = %v", err)
			}
		})
	}
}

func TestConsecutiveMapsReadTheirOwnStageInput(t *testing.T) {
	runtime := conformancetest.Runtime(t, run.Config{})
	leaf := mustProgram(t, mustDefinition(t, "test.increment", mustTransform(t, "increment", func(value int) (int, error) { return value + 1, nil })), "increment")
	var stages []Stage
	for _, id := range []string{"first", "second"} {
		stage, err := Map(MapConfig[int, int]{ID: id, Child: run.ChildBinding{Program: leaf}, MaxConcurrency: 1, MaxItems: 3})
		if err != nil {
			t.Fatal(err)
		}
		stages = append(stages, stage)
	}
	program, err := Compile[[]int, []int](runtime.Build(), Config{Name: "test.consecutive_maps", Description: "Apply two bounded maps.", Stages: stages})
	if err != nil {
		t.Fatal(err)
	}
	for _, sample := range [][2][]int{{{1, 2, 3}, {3, 4, 5}}, {{8, 9}, {10, 11}}} {
		if output, err := runtime.Run(t.Context(), program, sample[0]); err != nil || !slices.Equal(output, sample[1]) {
			t.Fatalf("map of %v = %v, %v", sample[0], output, err)
		}
	}
}

func TestSplitItemsAdmitsOnlyABoundedArray(t *testing.T) {
	items, err := splitItems(mustParse(t, "[ \n {\"value\": [1, 2]}, \"逗号,\\\"\", true , null ]"), 4)
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, item := range items {
		got = append(got, string(item.JSON()))
	}
	if !slices.Equal(got, []string{`{"value":[1,2]}`, `"逗号,\""`, `true`, `null`}) {
		t.Fatalf("items = %v", got)
	}
	for _, raw := range []string{`null`, `{}`, `3`} {
		if _, err := splitItems(mustParse(t, raw), 4); !errors.Is(err, ErrInvalidExecutionState) {
			t.Fatalf("split %s: %v", raw, err)
		}
	}
	if items, err := splitItems(mustParse(t, `[1,2,3]`), 2); !errors.Is(err, ErrItemLimitExceeded) || items != nil {
		t.Fatalf("split past the limit: %v, %v", items, err)
	}
}

func FuzzSplitAndJoinItems(f *testing.F) {
	f.Add([]byte(`[]`))
	f.Add([]byte(`[ null, true, -1.23e+07, 1e1000, ["a,b"], {"z":1,"a":2} ]`))
	f.Add([]byte(`[ "<,>", "文", "\\", "\u0022", [[{}], []] ]`))
	f.Fuzz(func(t *testing.T, raw []byte) {
		array, err := run.ParsePayload(raw)
		if err != nil || array.JSON()[0] != '[' {
			return
		}
		var want []jsontext.Value
		if err = jsonv2.Unmarshal(array.JSON(), &want); err != nil {
			t.Fatal(err)
		}
		items, err := splitItems(array, uint32(len(want)))
		if err != nil || len(items) != len(want) {
			t.Fatalf("split %s: %d items, %v", array.JSON(), len(items), err)
		}
		results := make([]AttemptResult[run.Payload], len(items))
		for index, item := range items {
			if !bytes.Equal(item.JSON(), want[index]) {
				t.Fatalf("item %d of %s = %s", index, array.JSON(), item.JSON())
			}
			results[index].Termination = mustTermination(t, fmt.Sprintf(`{"output":%s}`, item.JSON()))
		}
		joined, err := joinItems(t.Context(), results)
		if err != nil || !joined.value.Equal(array) {
			t.Fatalf("join = %s, %v, want %s", joined.value.JSON(), err, array.JSON())
		}
	})
}

func mustParse(t *testing.T, raw string) run.Payload {
	t.Helper()
	payload, err := run.ParsePayload([]byte(raw))
	if err != nil {
		t.Fatal(err)
	}
	return payload
}

func BenchmarkSplitItems(b *testing.B) {
	for _, shape := range []struct{ count, size int }{{4096, 1}, {1024, 8}, {4, 256 << 10}} {
		b.Run(fmt.Sprintf("count=%d/size=%d", shape.count, shape.size), func(b *testing.B) {
			array := mustPayload(b, slices.Repeat([]string{strings.Repeat("a", shape.size)}, shape.count))
			b.ReportAllocs()
			for b.Loop() {
				if items, err := splitItems(array, uint32(shape.count)); err != nil || len(items) != shape.count {
					b.Fatal(len(items), err)
				}
			}
		})
	}
}
