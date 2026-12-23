package interaction

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"testing"

	"github.com/Tangerg/scope/agent/internal/conformancetest"
	"github.com/Tangerg/scope/agent/run"
	"github.com/Tangerg/scope/agent/run/runtest"
	"github.com/Tangerg/scope/core/chat"
	"github.com/Tangerg/scope/core/tool"
)

func searchHistory(count int) Input {
	input := testInput()
	for i := range count {
		call := requested("lookup", fmt.Sprint(i))
		input.Messages = append(input.Messages,
			chat.NewAssistantMessage(chat.NewToolCallPart(call)),
			chat.NewToolMessage(chat.ToolResult{
				ID: call.ID, Name: call.Name, Output: must(tool.NewJSONOutput([]byte(`{"loaded":["hidden"]}`))),
				Discovery: &chat.ToolDiscoveryResult{Loaded: []string{"hidden"}},
			}),
		)
	}
	return input
}

func TestToolVisibilityFollowsTheRetainedTranscript(t *testing.T) {
	projections := 0
	tools := must(NewToolSet(ToolSetConfig{Entries: []ToolEntry{
		{Tool: scriptTool{name: "lookup", discover: func(output tool.Output) (*chat.ToolDiscoveryResult, error) {
			projections++
			return discoveryFromSearch(output)
		}}},
		{Tool: scriptTool{name: "hidden"}, Loading: chat.ToolLoadingDeferred},
	}}))
	d := must(newDefinition(Config{Name: "test.visibility", Description: "Offer admitted tools.", Tools: tools}))
	input := must(run.EncodePayload(searchHistory(1)))
	current := must(d.Start(input))
	if projections != 1 {
		t.Fatalf("start projected one search %d times", projections)
	}
	first := testTurn(1)
	advance(t, current, first.Step)
	if offered := sentRequest(t, current, first.EffectID(0)).Tools; len(offered) != 2 || offered[1].Name != "hidden" {
		t.Fatalf("missing tool after search: %v", offered)
	}
	snapshot := must(current.Snapshot())
	recovered := must(d.Restore(t.Context(), runtest.RestorePoint(input, snapshot, first.Process, first.EffectID(0).Position())))
	if projections != 2 || !must(recovered.Snapshot()).Payload().Equal(snapshot.Payload()) {
		t.Fatalf("restore must rebuild the view once from the transcript, projections=%d", projections)
	}
	for _, strategy := range []run.Execution{current, recovered} {
		response := callResponse(requested("hidden", "follow-up"))
		scheduled := advance(t, strategy, 2, run.Completion{Effect: first.EffectID(0), Outcome: must((resultEnvelope{ModelResult: response}).settlement())})
		dispatch := must(decodeEffect(scheduled.Effects()[0].Payload()))
		if dispatch.ToolCall == nil || dispatch.ToolCall.Call.Name != "hidden" {
			t.Fatal("the offered tool could not be dispatched")
		}
	}
	if projections != 2 {
		t.Fatalf("unchanged evidence reprojected %d times", projections-2)
	}
}

func BenchmarkToolVisibility(b *testing.B) {
	d := must(newDefinition(Config{Name: "test.visibility", Description: "Offer admitted tools.", Tools: contextDiscoveryTools()}))
	first, second := testTurn(1), testTurn(2)
	second.Inbox = must(run.NewInbox(run.Completion{Effect: first.EffectID(0), Outcome: must((resultEnvelope{ModelResult: finalResponse("done")}).settlement())}))
	for _, count := range []int{0, 1, 64} {
		b.Run(fmt.Sprint(count), func(b *testing.B) {
			ready := must(d.Start(must(run.EncodePayload(searchHistory(count))))).(*execution)
			b.ReportAllocs()
			for b.Loop() {
				current := *ready
				if _, err := current.Step(b.Context(), first); err != nil {
					b.Fatal(err)
				}
				if _, err := current.Step(b.Context(), second); err != nil {
					b.Fatal(err)
				}
			}
		})
	}
}

type namedSearch []string

func (n namedSearch) Search(context.Context, string, ToolDirectory) ([]string, error) { return n, nil }

func TestDeferredDelegateRunsOnlyAfterASearchDisclosesIt(t *testing.T) {
	runtime := conformancetest.Runtime(t, run.Config{})
	delegate := compiledDelegate(t, runtime.Build(), "worker", func(value delegateValue) (delegateValue, error) { return delegateValue{Value: value.Value * 2}, nil })
	tools := must(NewToolSet(ToolSetConfig{
		Entries:   []ToolEntry{{Delegate: delegate, Loading: chat.ToolLoadingDeferred}},
		Discovery: DiscoveryConfig{Searcher: namedSearch{"worker"}},
	}))
	work := chat.ToolCall{ID: "work", Name: "worker", Arguments: `{"value":3}`}
	proposals := []chat.ToolCall{work, {ID: "find", Name: chat.ToolSearchName, Arguments: `{"query":"double"}`}, work}
	var offered []int
	var results []chat.ToolResult
	program := compileTest(t, runtime, Config{Tools: tools, Model: CallModel(chat.ModelFunc(func(_ context.Context, request *chat.Request) (*chat.Response, error) {
		offered = append(offered, len(request.Tools))
		if last := request.Messages[len(request.Messages)-1]; last.Role == chat.RoleTool {
			results = append(results, *last.Parts[0].ToolResult)
		}
		if len(offered) > len(proposals) {
			return finalResponse("done"), nil
		}
		return callResponse(proposals[len(offered)-1]), nil
	}))})
	awaitOutput(t, startInteraction(t, runtime, program))
	if !slices.Equal(offered, []int{1, 1, 2, 2}) || !results[0].IsError || results[2].IsError || string(results[2].Output.Details) != `{"value":6}` {
		t.Fatalf("offered %v tools, results %+v", offered, results)
	}
}

func TestClientDiscoveryRequiresABoundProjection(t *testing.T) {
	search := scriptTool{name: chat.ToolSearchName}
	config := ToolSetConfig{
		Entries: []ToolEntry{
			{Tool: search},
			{Tool: scriptTool{name: "hidden"}, Loading: chat.ToolLoadingDeferred},
		},
		Discovery: DiscoveryConfig{Mode: chat.ToolDiscoveryClient},
	}
	if _, err := NewToolSet(config); !errors.Is(err, ErrInvalidToolSet) {
		t.Fatalf("ordinary tool acquired search authority by name: %v", err)
	}
	if _, err := NewToolSet(ToolSetConfig{Entries: config.Entries[:1]}); err != nil {
		t.Fatalf("reserved a name outside native discovery: %v", err)
	}
	search.discover = discoveryFromSearch
	for _, name := range []string{chat.ToolSearchName, "tool.search"} {
		search.name = name
		config.Entries[0].Tool = search
		if _, err := NewToolSet(config); err != nil {
			t.Fatalf("rejected %q exposed as %q with a bound projection: %v", name, chat.ToolSearchName, err)
		}
	}
}

func TestRejectedRoundStillRequiresBoundHostedDisclosures(t *testing.T) {
	tools := must(NewToolSet(ToolSetConfig{
		Entries:   []ToolEntry{{Tool: scriptTool{name: "hidden"}, Loading: chat.ToolLoadingDeferred}},
		Discovery: DiscoveryConfig{Mode: chat.ToolDiscoveryHosted},
	}))
	d := must(newDefinition(Config{Name: "test.visibility", Description: "Check hosted disclosures.", Tools: tools}))
	response := callResponse(requested("hidden", "truncated"))
	response.FinishReason = chat.FinishReasonLength
	response.Message.Parts = append(response.Message.Parts, chat.NewToolDiscoveryPart(chat.ToolDiscoveryItem{
		Provider: "fixture", Kind: chat.ToolDiscoveryOutput, Wire: []byte(`{}`),
		ToolDiscoveryResult: chat.ToolDiscoveryResult{Loaded: []string{"unknown"}},
	}))
	current := must(d.Start(must(run.EncodePayload(testInput()))))
	first, second := testTurn(1), testTurn(2)
	_ = must(current.Step(t.Context(), first))
	second.Inbox = must(run.NewInbox(run.Completion{Effect: first.EffectID(0), Outcome: must((resultEnvelope{ModelResult: response}).settlement())}))
	if _, err := current.Step(t.Context(), second); !errors.Is(err, ErrInvalidProtocol) {
		t.Fatalf("truncation bypassed hosted disclosure admission: %v", err)
	}
	response.Message.Parts[1].Discovery.Loaded[0] = "hidden"
	current = must(d.Start(must(run.EncodePayload(testInput()))))
	advance(t, current, 1)
	advance(t, current, 2, run.Completion{Effect: first.EffectID(0), Outcome: must((resultEnvelope{ModelResult: response}).settlement())})
	dispatched := advance(t, current, 3, run.Completion{Effect: second.EffectID(0), Outcome: must((resultEnvelope{ModelResult: callResponse(requested("hidden", "later"))}).settlement())})
	if call := must(decodeEffect(dispatched.Effects()[0].Payload())).ToolCall; call == nil || call.Call.Name != "hidden" {
		t.Fatal("a valid disclosure did not survive the rejected round")
	}
}
