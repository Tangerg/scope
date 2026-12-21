package interaction

import (
	"errors"
	"fmt"
	"testing"

	"github.com/Tangerg/scope/agent/run"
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
				ID: call.ID, Name: call.Name, Output: mustValue(tool.NewJSONOutput([]byte(`{"loaded":["hidden"]}`))),
				Discovery: &chat.ToolDiscoveryResult{Loaded: []string{"hidden"}},
			}),
		)
	}
	return input
}

func TestToolVisibilityFollowsTheRetainedTranscript(t *testing.T) {
	projections := 0
	tools := mustValue(NewToolSet(ToolSetConfig{Entries: []ToolEntry{
		{Tool: scriptTool{name: "lookup", discover: func(output tool.Output) (*chat.ToolDiscoveryResult, error) {
			projections++
			return discoveryFromSearch(output)
		}}},
		{Tool: scriptTool{name: "hidden"}, Loading: chat.ToolLoadingDeferred},
	}}))
	d := mustValue(newDefinition(Config{Name: "test.visibility", Description: "Offer admitted tools.", Tools: tools}))
	current := mustValue(d.Start(mustValue(run.EncodePayload(searchHistory(1)))))
	if projections != 1 {
		t.Fatalf("start projected one search %d times", projections)
	}
	snapshot := mustValue(current.Snapshot())
	recovered := mustValue(d.Restore(t.Context(), run.RestorePoint{State: snapshot}))
	if projections != 2 || !mustValue(recovered.Snapshot()).Payload().Equal(snapshot.Payload()) {
		t.Fatalf("restore must rebuild the view once from the transcript, projections=%d", projections)
	}
	for _, strategy := range []run.Execution{current, recovered} {
		first := testTurn(1)
		offered := mustValue(strategy.Step(t.Context(), first))
		model := mustValue(decodeEffect(offered.Effects()[0].Payload())).ModelCall
		if len(model.Request.Tools) != 2 || model.Request.Tools[1].Name != "hidden" {
			t.Fatalf("missing tool after search: %v", model.Request.Tools)
		}
		second := testTurn(2)
		response := callResponse(requested("hidden", "follow-up"))
		second.Messages = mustValue(run.NewInbox(run.Completion{Effect: first.EffectID(0), Outcome: mustValue((resultEnvelope{ModelResult: response}).settlement())}))
		_ = mustValue(strategy.Step(t.Context(), second))
		scheduled := mustValue(strategy.Step(t.Context(), testTurn(3)))
		dispatch := mustValue(decodeEffect(scheduled.Effects()[0].Payload()))
		if dispatch.ToolCall == nil || dispatch.ToolCall.Call.Name != "hidden" {
			t.Fatal("the offered tool could not be dispatched")
		}
	}
	if projections != 2 {
		t.Fatalf("unchanged evidence reprojected %d times", projections-2)
	}
}

func BenchmarkToolVisibility(b *testing.B) {
	d := mustValue(newDefinition(Config{Name: "test.visibility", Description: "Offer admitted tools.", Tools: contextDiscoveryTools()}))
	first, second := testTurn(1), testTurn(2)
	second.Messages = mustValue(run.NewInbox(run.Completion{Effect: first.EffectID(0), Outcome: mustValue((resultEnvelope{ModelResult: finalResponse("done")}).settlement())}))
	for _, count := range []int{0, 1, 64} {
		b.Run(fmt.Sprint(count), func(b *testing.B) {
			ready := mustValue(d.Start(mustValue(run.EncodePayload(searchHistory(count))))).(*execution)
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
	tools := mustValue(NewToolSet(ToolSetConfig{
		Entries:   []ToolEntry{{Tool: scriptTool{name: "hidden"}, Loading: chat.ToolLoadingDeferred}},
		Discovery: DiscoveryConfig{Mode: chat.ToolDiscoveryHosted},
	}))
	d := mustValue(newDefinition(Config{Name: "test.visibility", Description: "Check hosted disclosures.", Tools: tools}))
	response := callResponse(requested("hidden", "truncated"))
	response.FinishReason = chat.FinishReasonLength
	response.Message.Parts = append(response.Message.Parts, chat.NewToolDiscoveryPart(chat.ToolDiscoveryItem{
		Provider: "fixture", Kind: chat.ToolDiscoveryOutput, Wire: []byte(`{}`),
		ToolDiscoveryResult: chat.ToolDiscoveryResult{Loaded: []string{"unknown"}},
	}))
	state := executionState{
		WorkingContext: workingContext{Input: testInput()}, ModelCallCount: 1,
		ToolRound: &toolCallRound{Response: response, Results: []toolCallResult{rejectedCallResult("truncated")}},
	}
	if _, err := d.Restore(t.Context(), run.RestorePoint{State: mustValue(state.snapshot())}); !errors.Is(err, ErrInvalidExecutionState) {
		t.Fatalf("rejected round restored with an unbound disclosure: %v", err)
	}
	current := mustValue(d.Start(mustValue(run.EncodePayload(testInput()))))
	first, second := testTurn(1), testTurn(2)
	_ = mustValue(current.Step(t.Context(), first))
	second.Messages = mustValue(run.NewInbox(run.Completion{Effect: first.EffectID(0), Outcome: mustValue((resultEnvelope{ModelResult: response}).settlement())}))
	if _, err := current.Step(t.Context(), second); !errors.Is(err, ErrInvalidProtocol) {
		t.Fatalf("truncation bypassed hosted disclosure admission: %v", err)
	}
	response.Message.Parts[1].Discovery.Loaded[0] = "hidden"
	recovered := mustValue(d.Restore(t.Context(), run.RestorePoint{State: mustValue(state.snapshot())}))
	_ = mustValue(recovered.Step(t.Context(), testTurn(3)))
	next := testTurn(4)
	next.Messages = mustValue(run.NewInbox(run.Completion{Effect: testTurn(3).EffectID(0), Outcome: mustValue((resultEnvelope{ModelResult: callResponse(requested("hidden", "later"))}).settlement())}))
	_ = mustValue(recovered.Step(t.Context(), next))
	dispatched := mustValue(recovered.Step(t.Context(), testTurn(5)))
	if call := mustValue(decodeEffect(dispatched.Effects()[0].Payload())).ToolCall; call == nil || call.Call.Name != "hidden" {
		t.Fatal("a valid disclosure did not survive the rejected round")
	}
}
