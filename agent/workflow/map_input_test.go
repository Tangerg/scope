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
)

func TestMapInputWindowsDecodeOnlyTheirItems(t *testing.T) {
	var decoded []string
	source := mapSource{maxItems: 4, decodeItem: func(value jsontext.Value) (run.Payload, error) {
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
	source := mapSource{maxItems: 2, decodeItem: func(jsontext.Value) (run.Payload, error) {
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
			source := mapSource{maxItems: count, decodeItem: run.ParsePayload}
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

func BenchmarkMapAdmission(b *testing.B) {
	for _, test := range []struct{ count, size, limit int }{
		{1024, 8, 1024},
		{4, 256 << 10, 4},
		{4, 256 << 10, 1},
	} {
		item := `"` + strings.Repeat("a", test.size) + `"`
		raw, err := run.ParsePayload([]byte("[" + strings.Repeat(item+",", test.count-1) + item + "]"))
		if err != nil {
			b.Fatal(err)
		}
		b.Run(fmt.Sprintf("count=%d/size=%d/limit=%d", test.count, test.size, test.limit), func(b *testing.B) {
			source := mapSource{maxItems: uint32(test.limit), decodeItem: decodeMapItem[string]}
			b.ReportAllocs()
			for b.Loop() {
				v, err := source.prepareInput(b.Context(), raw)
				if test.limit < test.count {
					if !errors.Is(err, errMapMaxItemsExceeded) {
						b.Fatalf("missing limit error: %v", err)
					}
				} else if err != nil || int(v.count) != test.count {
					b.Fatalf("invalid admission: %v", err)
				}
			}
		})
	}
}

func FuzzMapInputWindows(f *testing.F) {
	f.Add([]byte(`[]`))
	f.Add([]byte(`[ null, true, -1.23e+07, 1e1000, ["a,b"], {"z":1,"a":2} ]`))
	f.Add([]byte(`[ "<,>", "文", "\\", "\u0022", [[{}], []] ]`))
	f.Fuzz(func(t *testing.T, raw []byte) {
		payload, err := run.ParsePayload(raw)
		if err != nil {
			return
		}
		canonical := payload.JSON()
		if canonical[0] != '[' {
			return
		}
		var want []jsontext.Value
		if err = jsonv2.Unmarshal(canonical, &want); err != nil {
			t.Fatal(err)
		}
		source := mapSource{maxItems: uint32(len(want) + 1), decodeItem: run.ParsePayload}
		input, err := source.prepareInput(t.Context(), payload)
		if err != nil || int(input.count) != len(want) {
			t.Fatalf("index %s: %v", canonical, err)
		}
		for i := len(want) - 1; i >= 0; i-- {
			got, err := input.itemAt(t.Context(), uint32(i))
			if err != nil || !bytes.Equal(got.JSON(), want[i]) {
				t.Fatalf("item %d of %s: got %s, %v, want %s", i, canonical, got.JSON(), err, want[i])
			}
		}
	})
}

func TestMapCancellationDuringWindowPreparation(t *testing.T) {
	for _, stop := range []int{1, 2} {
		t.Run(fmt.Sprintf("after_%d", stop), func(t *testing.T) {
			stage, input := fanoutRestoreFixture(t, StageKindMap)
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			decode := stage.fanout.mapping.decodeItem
			decoded := 0
			stage.fanout.mapping.decodeItem = func(item jsontext.Value) (run.Payload, error) {
				decoded++
				value, err := decode(item)
				if decoded == stop {
					cancel()
				}
				return value, err
			}
			definition := mustDefinition(t, "test.cancel_window", stage)
			execution, err := definition.Start(input)
			if err != nil {
				t.Fatal(err)
			}
			transition, err := execution.Step(ctx, testTurn(1))
			if !errors.Is(err, context.Canceled) || errors.Is(err, ErrInvalidExecutionState) || decoded != stop || transition.Valid() {
				t.Fatalf("canceled window decoded %d items and published %d effects: %v", decoded, len(transition.Effects()), err)
			}
		})
	}
}
