package workflow

import (
	"context"
	"encoding/json/jsontext"
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/Tangerg/scope/agent/internal/conformancetest"
	"github.com/Tangerg/scope/agent/run"
)

func TestMapInputWindowsDecodeOnlyTheirItems(t *testing.T) {
	var decoded []string
	source := mapSource{codec: mapValueCodec{id: "test.window", maxItems: 4}, decodeItem: func(value jsontext.Value) (run.Payload, error) {
		decoded = append(decoded, string(value))
		return run.ParsePayload(value)
	}}
	payload, err := run.ParsePayload([]byte("[ \n {\"value\": [1, 2]}, \"逗号,\\\"\", true , null ]"))
	if err != nil {
		t.Fatal(err)
	}
	input, err := source.prepareInput(t.Context(), payload)
	if err != nil || input.count != 4 || len(decoded) != 0 {
		t.Fatalf("input validation decoded items: decoded=%v error=%v", decoded, err)
	}
	for _, sample := range []struct {
		index uint32
		want  string
	}{
		{1, `"逗号,\""`},
		{2, `true`},
		{3, `null`},
		{0, `{"value":[1,2]}`},
	} {
		decoded = nil
		value, err := input.itemAt(t.Context(), sample.index)
		if err != nil || !slices.Equal(decoded, []string{sample.want}) || string(value.JSON()) != sample.want {
			t.Fatalf("item %d: decoded=%v value=%s error=%v", sample.index, decoded, value.JSON(), err)
		}
	}
	for start, want := range map[int]int{0: 3, 3: 1, 4: 0, 1: -1, 5: -1} {
		width, err := input.windowLen(start, 3)
		if want == -1 {
			if !errors.Is(err, ErrInvalidExecutionState) {
				t.Fatalf("invalid window %d accepted: %v", start, err)
			}
		} else if err != nil || width != want {
			t.Fatalf("window %d: width=%d want=%d error=%v", start, width, want, err)
		}
	}
	if _, err := input.itemAt(t.Context(), input.count); !errors.Is(err, ErrInvalidExecutionState) {
		t.Fatalf("out-of-bounds item accepted: %v", err)
	}
	canceled, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err := input.itemAt(canceled, 0); !errors.Is(err, context.Canceled) {
		t.Fatalf("canceled read decoded an item: %v", err)
	}
}

func TestMapInputRejectsNonArraysOrExcessiveArraysBeforeDecoding(t *testing.T) {
	source := mapSource{codec: mapValueCodec{id: "test.input", maxItems: 2}, decodeItem: func(jsontext.Value) (run.Payload, error) {
		t.Fatal("input validation decoded a typed item")
		return run.Payload{}, nil
	}}
	for _, raw := range []string{`null`, `{}`, `[1,2,3]`} {
		payload, err := run.ParsePayload([]byte(raw))
		if err != nil {
			t.Fatal(err)
		}
		if _, err := source.prepareInput(t.Context(), payload); !errors.Is(err, ErrInvalidExecutionState) {
			t.Fatalf("invalid array %s: %v", raw, err)
		}
	}
	canceled, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err := source.prepareInput(canceled, mustPayload(t, []int{1})); !errors.Is(err, context.Canceled) {
		t.Fatalf("canceled indexing succeeded: %v", err)
	}
}

func TestConsecutiveMapsDeriveWindowsFromTheirOwnStageInput(t *testing.T) {
	runtime := conformancetest.Runtime(t, run.Config{})
	transform := mustTransform(t, "increment", func(value int) (int, error) { return value + 1, nil })
	leaf, err := Compile[int, int](runtime.Compiler(), Config{Name: "test.map_leaf", Description: "Increment one item.", Revision: "increment", Stages: []Stage{transform}})
	if err != nil {
		t.Fatal(err)
	}
	var stages []Stage
	for _, id := range []string{"first", "second"} {
		stage, stageErr := Map(MapConfig[int, int]{ID: id, Child: run.ChildBinding{Program: leaf.Erase()}, WindowSize: 1, MaxItems: 3})
		if stageErr != nil {
			t.Fatal(stageErr)
		}
		stages = append(stages, stage)
	}
	program, err := Compile[[]int, []int](runtime.Compiler(), Config{Name: "test.consecutive_maps", Description: "Apply two bounded maps.", Stages: stages})
	if err != nil {
		t.Fatal(err)
	}
	for _, input := range [][]int{{1, 2, 3}, {8, 9}} {
		output, err := runtime.Run(t.Context(), program, input)
		if err != nil {
			t.Fatal(err)
		}
		if len(output) != len(input) {
			t.Fatalf("map changed the item count: input=%v output=%v", input, output)
		}
		for index, value := range output {
			if value != input[index]+2 {
				t.Fatalf("map reused another stage or execution's input: input=%v output=%v", input, output)
			}
		}
	}
}

func BenchmarkMapAllWindows(b *testing.B) {
	for _, count := range []uint32{1000, 2000, 4000} {
		b.Run(fmt.Sprintf("items_%d_window_1", count), func(b *testing.B) {
			raw, err := run.ParsePayload([]byte("[" + strings.Repeat("0,", int(count)-1) + "0]"))
			if err != nil {
				b.Fatal(err)
			}
			source := mapSource{codec: mapValueCodec{id: "benchmark", maxItems: count}, decodeItem: func(value jsontext.Value) (run.Payload, error) { return run.ParsePayload(value) }}
			b.ReportAllocs()
			for b.Loop() {
				input, err := source.prepareInput(b.Context(), raw)
				if err != nil || input.count != count {
					b.Fatalf("invalid input: %v", err)
				}
				for start := uint32(0); start < count; start++ {
					width, err := input.windowLen(int(start), 1)
					if err != nil || width != 1 {
						b.Fatalf("invalid width: %v", err)
					}
					value, err := input.itemAt(b.Context(), start)
					if err != nil || !value.Valid() {
						b.Fatalf("invalid window: %v", err)
					}
				}
			}
		})
	}
}
