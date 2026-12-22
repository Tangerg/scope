package interaction

import (
	"context"
	"fmt"
	"reflect"
	"sync"
	"testing"

	"github.com/Tangerg/scope/agent/internal/conformancetest"
	"github.com/Tangerg/scope/agent/run"
	"github.com/Tangerg/scope/core/chat"
	"github.com/Tangerg/scope/core/tool"
)

func toolRoundHistory(t testing.TB, rounds int) (*run.Runtime, run.Program[Input, Output], run.Log) {
	t.Helper()
	store := run.NewMemoryStore()
	runtime := conformancetest.Runtime(t, run.Config{Store: store})
	echo := scriptTool{name: "echo", invoke: func(_ context.Context, input tool.Invocation) (tool.Result, error) {
		return tool.Result{Output: tool.NewTextOutput(requestedCall(input))}, nil
	}}
	models := 0
	model := chat.ModelFunc(func(context.Context, *chat.Request) (*chat.Response, error) {
		models++
		if models <= rounds {
			return callResponse(requested("echo", fmt.Sprintf("call-%d", models))), nil
		}
		return finalResponse("done"), nil
	})
	program := compileTest(t, runtime, Config{Model: CallModel(model), Tools: toolSetTest(t, echo)})
	handle := startInteraction(t, runtime, program)
	awaitOutput(t, handle)
	return runtime, program, mustValue(runtime.History(t.Context(), handle.ID()))
}

func roundEntries(rounds []RoundResults) [][]ResultEntry {
	entries := make([][]ResultEntry, len(rounds))
	for index, round := range rounds {
		entries[index] = round.Entries()
	}
	return entries
}

func TestHistoryProjectionSeparatesStoresWithIdenticalCoordinates(t *testing.T) {
	first := conformancetest.Runtime(t, run.Config{Store: run.NewMemoryStore()})
	second := conformancetest.Runtime(t, run.Config{Store: run.NewMemoryStore()})
	echo := scriptTool{name: "echo", invoke: func(_ context.Context, input tool.Invocation) (tool.Result, error) {
		return tool.Result{Output: tool.NewTextOutput(requestedCall(input))}, nil
	}}
	replies := []*chat.Response{
		callResponse(requested("echo", "red")), finalResponse("done"),
		callResponse(requested("echo", "blue")), finalResponse("done"),
	}
	model := chat.ModelFunc(func(context.Context, *chat.Request) (*chat.Response, error) {
		reply := replies[0]
		replies = replies[1:]
		return reply, nil
	})
	program := compileTest(t, first, Config{Model: CallModel(model), Tools: toolSetTest(t, echo)})
	history := func(runtime *run.Runtime) run.Log {
		handle := startInteraction(t, runtime, program)
		awaitOutput(t, handle)
		return mustValue(runtime.History(t.Context(), handle.ID()))
	}
	a, b := history(first), history(second)
	if a.Root != b.Root || a.Head() != b.Head() || a.Epoch() != b.Epoch() {
		t.Fatal("expected two independent histories with identical coordinates")
	}
	for _, test := range []struct {
		log  run.Log
		want string
	}{{a, "red"}, {b, "blue"}, {a, "red"}} {
		rounds := mustValue(ProjectHistory(test.log, program.ProgramRef())).SettledResults()
		if got := rounds[0].Entries()[0].Call.ID; got != test.want {
			t.Fatalf("tool call = %q, want %q", got, test.want)
		}
	}
}

func TestHistoryProjectionOwnsOneSnapshot(t *testing.T) {
	_, program, log := toolRoundHistory(t, 3)
	projection := mustValue(ProjectHistory(log, program.ProgramRef()))
	rounds := projection.SettledResults()
	if len(rounds) != 3 {
		t.Fatalf("complete history projected %d rounds", len(rounds))
	}
	want := roundEntries(rounds)
	rounds[0] = RoundResults{}
	log.Entries[2].LSN++
	if _, err := ProjectHistory(log, program.ProgramRef()); err == nil {
		t.Fatal("an invalid prefix reused a projected history")
	}
	var wg sync.WaitGroup
	for range 8 {
		wg.Go(func() {
			if got := roundEntries(projection.SettledResults()); !reflect.DeepEqual(got, want) {
				t.Errorf("concurrent snapshot read = %v, want %v", got, want)
			}
		})
	}
	wg.Wait()
}

func TestHistoryProjectionAttributesEachToolEffectToItsProposal(t *testing.T) {
	_, program, log := toolRoundHistory(t, 2)
	projection := mustValue(ProjectHistory(log, program.ProgramRef()))
	var attributed []string
	for _, intent := range loggedIntents(log) {
		attribution, found := projection.ToolAttribution(intent.ID)
		if _, isTool := mustValue(DecodeDispatchIntent(intent.Effect)).(ToolCallIntent); isTool != found {
			t.Fatalf("Effect %s attributed=%t, Tool call=%t", intent.ID, found, isTool)
		}
		if found {
			if attribution.Reference() != intent.ID || attribution.ToolCallIndex() != 0 || attribution.ModelEffectID().Process != intent.ID.Process {
				t.Fatalf("Effect %s attributed to %+v", intent.ID, attribution)
			}
			attributed = append(attributed, fmt.Sprintf("%d:%s", attribution.ModelCallSequence(), attribution.ToolCall().ID))
		}
	}
	if want := []string{"1:call-1", "2:call-2"}; !reflect.DeepEqual(attributed, want) {
		t.Fatalf("attributions = %v, want %v", attributed, want)
	}
}

func TestTranscriptReadOwnsItsProposalAndResults(t *testing.T) {
	_, program, log := toolRoundHistory(t, 1)
	projection := mustValue(ProjectHistory(log, program.ProgramRef()))
	first := projection.ToolTranscript(log.Root)
	want := []chat.Message{first[0].Clone(), first[1].Clone()}
	first[0].Parts[0].ToolCall.Name = "edited"
	first[1].Parts[0].ToolResult.Output.Content[0].Text = "edited"
	if next := projection.ToolTranscript(log.Root); !reflect.DeepEqual(next, want) {
		t.Fatalf("caller edits changed a subsequent transcript: %+v", next)
	}
	entry := projection.SettledResults()[0].Entries()[0]
	if entry.Call != *want[0].Parts[0].ToolCall || !reflect.DeepEqual(entry.Result, *want[1].Parts[0].ToolResult) {
		t.Fatal("snapshot and transcript disagree on the committed exchange")
	}
}

func BenchmarkSettledResultsReread(b *testing.B) {
	const rounds = 16
	_, program, log := toolRoundHistory(b, rounds)
	projection := mustValue(ProjectHistory(log, program.ProgramRef()))
	if got := projection.SettledResults(); len(got) != rounds {
		b.Fatalf("got %d rounds, want %d", len(got), rounds)
	}
	b.ReportAllocs()
	for b.Loop() {
		results := projection.SettledResults()
		if len(results) != rounds {
			b.Fatalf("reread returned %d rounds", len(results))
		}
	}
}
