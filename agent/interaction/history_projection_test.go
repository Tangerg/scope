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

func toolRoundHistory(t testing.TB, rounds int) (run.Program[Input, Output], run.Log) {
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
	return program, mustValue(runtime.History(t.Context(), handle.ID()))
}

func roundDigests(t *testing.T, rounds []RoundResults) []string {
	t.Helper()
	digests := make([]string, len(rounds))
	for index, round := range rounds {
		digests[index] = round.Digest().String()
	}
	return digests
}

// Each read must reach the same verdict as a fresh projection of that history,
// whatever the projection remembers from earlier reads.
func TestHistoryProjectionRereadsMatchFreshProjection(t *testing.T) {
	program, log := toolRoundHistory(t, 3)
	projection := mustValue(NewHistoryProjection(program))
	var prefix run.Log
	for end := range log.Entries {
		prefix = run.Log{Root: log.Root, Entries: log.Entries[:end+1]}
		if prefix.Validate() != nil {
			continue
		}
		fresh, freshErr := mustValue(NewHistoryProjection(program)).SettledResults(prefix)
		reread, rereadErr := projection.SettledResults(prefix)
		if (freshErr == nil) != (rereadErr == nil) || !reflect.DeepEqual(roundDigests(t, fresh), roundDigests(t, reread)) {
			t.Fatalf("prefix %d: reread %v/%v, fresh %v/%v", end+1, roundDigests(t, reread), rereadErr, roundDigests(t, fresh), freshErr)
		}
	}
	if got := mustValue(projection.SettledResults(log)); len(got) != 3 {
		t.Fatalf("complete history projected %d rounds", len(got))
	}
	earlier := run.Log{Root: log.Root, Entries: log.Entries[:len(log.Entries)/2]}
	for earlier.Validate() != nil {
		earlier.Entries = earlier.Entries[:len(earlier.Entries)-1]
	}
	fresh := roundDigests(t, mustValue(mustValue(NewHistoryProjection(program)).SettledResults(earlier)))
	if got := roundDigests(t, mustValue(projection.SettledResults(earlier))); !reflect.DeepEqual(got, fresh) {
		t.Fatalf("an earlier history after a later one projected %v, want %v", got, fresh)
	}

	var wg sync.WaitGroup
	want := roundDigests(t, mustValue(projection.SettledResults(log)))
	for range 8 {
		wg.Go(func() {
			got, err := projection.SettledResults(log)
			if err != nil || !reflect.DeepEqual(roundDigests(t, got), want) {
				t.Errorf("concurrent read = %v, %v", got, err)
			}
		})
	}
	wg.Wait()
}

func TestHistoryProjectionAttributesEachToolEffectToItsProposal(t *testing.T) {
	program, log := toolRoundHistory(t, 2)
	projection := mustValue(NewHistoryProjection(program))
	var attributed []string
	for _, intent := range loggedIntents(log) {
		attribution, found, err := projection.ToolAttribution(log, intent.ID)
		if err != nil {
			t.Fatal(err)
		}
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
	program, log := toolRoundHistory(t, 1)
	projection := mustValue(NewHistoryProjection(program))
	first := mustValue(projection.ToolTranscript(log, log.Root))
	want := []chat.Message{first[0].Clone(), first[1].Clone()}
	first[0].Parts[0].ToolCall.Name = "edited"
	first[1].Parts[0].ToolResult.Output.Content[0].Text = "edited"
	if next := mustValue(projection.ToolTranscript(log, log.Root)); !reflect.DeepEqual(next, want) {
		t.Fatalf("caller edits changed a subsequent transcript: %+v", next)
	}
	entry := mustValue(projection.SettledResults(log))[0].Entries()[0]
	if entry.Call != *want[0].Parts[0].ToolCall || !reflect.DeepEqual(entry.Result, *want[1].Parts[0].ToolResult) {
		t.Fatal("snapshot and transcript disagree on the committed exchange")
	}
}

func BenchmarkSettledResultsReread(b *testing.B) {
	const rounds = 16
	program, log := toolRoundHistory(b, rounds)
	projection := mustValue(NewHistoryProjection(program))
	if got := mustValue(projection.SettledResults(log)); len(got) != rounds {
		b.Fatalf("got %d rounds, want %d", len(got), rounds)
	}
	b.ReportAllocs()
	for b.Loop() {
		results, err := projection.SettledResults(log)
		if err != nil || len(results) != rounds {
			b.Fatalf("reread returned %d rounds, error %v", len(results), err)
		}
	}
}
