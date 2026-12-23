package interaction

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"testing"

	"github.com/Tangerg/scope/agent/internal/conformancetest"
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
				ID: call.ID, Name: call.Name, Output: must(tool.NewJSONOutput([]byte(`{"loaded":["hidden"]}`))),
				Discovery: &chat.ToolDiscoveryResult{Loaded: []string{"hidden"}},
			}),
		)
	}
	return input
}

func TestADisclosedToolStaysOfferedAcrossRestore(t *testing.T) {
	d := must(newDefinition(Config{Name: "test.visibility", Description: "Offer admitted tools.", Tools: contextDiscoveryTools()}))
	input := must(run.EncodePayload(searchHistory(1)))
	current := must(d.Start(input))
	first := testTurn(1)
	advance(t, current, first.Step)
	if offered := sentRequest(t, current, first.EffectID(0)).Tools; len(offered) != 2 || offered[1].Name != "hidden" {
		t.Fatalf("missing tool after search: %v", offered)
	}
	snapshot := must(current.Snapshot())
	recovered := must(d.Restore(t.Context(), run.RestorePoint{Process: first.Process, Input: input, State: snapshot}))
	if !must(recovered.Snapshot()).Payload().Equal(snapshot.Payload()) {
		t.Fatal("restore changed the recorded state")
	}
	for _, strategy := range []run.Execution{current, recovered} {
		response := callResponse(requested("hidden", "follow-up"))
		scheduled := advance(t, strategy, 2, run.Completion{Effect: first.EffectID(0), Outcome: must((resultEnvelope{ModelResult: response}).settlement())})
		dispatch := must(decodeEffect(scheduled.Effects()[0].Payload()))
		if dispatch.ToolCall == nil || dispatch.ToolCall.Call.Name != "hidden" {
			t.Fatal("the offered tool could not be dispatched")
		}
	}
}

func TestAConversationOutlivesTheToolSetThatDisclosedItsTools(t *testing.T) {
	loaded := chat.ToolDiscoveryResult{Loaded: []string{"removed", "eager", "deferred"}}
	searched := []chat.Message{
		chat.NewUserMessage(chat.NewTextPart("find the tools")),
		chat.NewAssistantMessage(chat.NewToolCallPart(requested("removed_search", "search"))),
		chat.NewToolMessage(chat.ToolResult{ID: "search", Name: "removed_search", Output: tool.NewTextOutput("three tools"), Discovery: &loaded}),
	}
	hosted := []chat.Message{
		chat.NewUserMessage(chat.NewTextPart("find the tools")),
		chat.NewAssistantMessage(chat.NewToolDiscoveryPart(chat.ToolDiscoveryItem{
			Provider: "fixture", Kind: chat.ToolDiscoveryOutput, Wire: []byte(`{}`), ToolDiscoveryResult: loaded,
		}), chat.NewTextPart("found")),
	}
	eager, deferred := ToolEntry{Tool: scriptTool{name: "eager"}}, ToolEntry{Tool: scriptTool{name: "deferred"}, Loading: chat.ToolLoadingDeferred}
	other := ToolEntry{Tool: scriptTool{name: "other"}, Loading: chat.ToolLoadingDeferred}
	search := DiscoveryConfig{Searcher: namedSearch{"other"}}
	for _, row := range []struct {
		name    string
		tools   ToolSet
		offered []string
	}{
		{"no tools", ToolSet{}, nil},
		{"every tool eager", toolSetTest(t, scriptTool{name: "eager"}, scriptTool{name: "deferred"}), []string{"eager", "deferred"}},
		{"one tool still deferred", must(NewToolSet(ToolSetConfig{Entries: []ToolEntry{eager, deferred, other}, Discovery: search})), []string{"eager", chat.ToolSearchName, "deferred"}},
		{"another search", must(NewToolSet(ToolSetConfig{Entries: []ToolEntry{other}, Discovery: search})), []string{chat.ToolSearchName}},
		{"hosted search", must(NewToolSet(ToolSetConfig{Entries: []ToolEntry{eager, other}, Discovery: DiscoveryConfig{Mode: chat.ToolDiscoveryHosted}})), []string{"eager"}},
	} {
		for kind, history := range map[string][]chat.Message{"client": searched, "hosted": hosted} {
			t.Run(row.name+" after a "+kind+" search", func(t *testing.T) {
				d := must(newDefinition(Config{Name: "test.visibility", Description: "Continue an older conversation.", Tools: row.tools}))
				input := must(run.EncodePayload(Input{Messages: slices.Concat(history, testInput().Messages)}))
				current, err := d.Start(input)
				if err != nil {
					t.Fatal(err)
				}
				advance(t, current, 1)
				var names []string
				for _, definition := range sentRequest(t, current, testTurn(1).EffectID(0)).Tools {
					names = append(names, definition.Name)
				}
				if !slices.Equal(names, row.offered) {
					t.Fatalf("offered %q, want %q", names, row.offered)
				}
			})
		}
	}
}

func TestRecoveryKeepsTheDisclosureItsToolProjectedThen(t *testing.T) {
	question := must(newInputRequest([]byte(`"Continue?"`), []byte(`{"type":"boolean"}`), []byte(`null`)))
	compile := func(runtime *run.Runtime, project func(tool.Output) (*chat.ToolDiscoveryResult, error)) run.Program[Input, Output] {
		lookup := scriptTool{name: "lookup", discover: project, invoke: func(context.Context, tool.Invocation) (tool.Result, error) {
			return tool.Result{Output: must(tool.NewJSONOutput([]byte(`{"loaded":["hidden"]}`)))}, nil
		}}
		hidden := scriptTool{name: "hidden", direct: true, invoke: func(_ context.Context, invocation tool.Invocation) (tool.Result, error) {
			if _, resumed := invocation.Continuation(); !resumed {
				return tool.Result{InputRequest: &question}, nil
			}
			return tool.Result{Output: tool.NewTextOutput("found")}, nil
		}}
		return compileTest(t, runtime, Config{
			Tools: must(NewToolSet(ToolSetConfig{Entries: []ToolEntry{{Tool: lookup}, {Tool: hidden, Loading: chat.ToolLoadingDeferred}}})),
			Model: CallModel(chat.ModelFunc(func(_ context.Context, request *chat.Request) (*chat.Response, error) {
				if len(request.Tools) == 1 {
					return callResponse(requested("lookup", "search")), nil
				}
				return callResponse(requested("hidden", "use")), nil
			})),
		})
	}
	store := run.NewMemoryStore()
	original := conformancetest.Runtime(t, run.Config{Store: store})
	program := compile(original, discoveryFromSearch)
	handle := startInteraction(t, original, program)
	var pending PendingToolInput
	awaitInspection(t, original, handle.ID(), func(view run.TreeInspection) bool {
		inputs := PendingToolInputs(program, view)
		if len(inputs) == 1 {
			pending = inputs[0]
		}
		return len(inputs) == 1
	})
	if err := original.Close(t.Context()); err != nil {
		t.Fatal(err)
	}
	replacement := conformancetest.Runtime(t, run.Config{Store: store})
	rewritten := compile(replacement, func(tool.Output) (*chat.ToolDiscoveryResult, error) {
		return nil, errors.New("the search output has a new shape")
	})
	recovered, err := replacement.Recover(t.Context(), rewritten, handle.ID())
	if err != nil {
		t.Fatal(err)
	}
	if err := recovered.Answer(t.Context(), pending.WaitID(), true); err != nil {
		t.Fatal(err)
	}
	if output := awaitOutput(t, recovered); len(output.DirectToolResults) != 1 {
		t.Fatalf("output = %+v", output)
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

func TestARejectedRoundKeepsItsHostedDisclosure(t *testing.T) {
	tools := must(NewToolSet(ToolSetConfig{
		Entries:   []ToolEntry{{Tool: scriptTool{name: "hidden"}, Loading: chat.ToolLoadingDeferred}},
		Discovery: DiscoveryConfig{Mode: chat.ToolDiscoveryHosted},
	}))
	d := must(newDefinition(Config{Name: "test.visibility", Description: "Check hosted disclosures.", Tools: tools}))
	response := callResponse(requested("hidden", "truncated"))
	response.FinishReason = chat.FinishReasonLength
	response.Message.Parts = append(response.Message.Parts, chat.NewToolDiscoveryPart(chat.ToolDiscoveryItem{
		Provider: "fixture", Kind: chat.ToolDiscoveryOutput, Wire: []byte(`{}`),
		ToolDiscoveryResult: chat.ToolDiscoveryResult{Loaded: []string{"hidden"}},
	}))
	current := must(d.Start(testPayload()))
	advance(t, current, 1)
	advance(t, current, 2, run.Completion{Effect: testTurn(1).EffectID(0), Outcome: must((resultEnvelope{ModelResult: response}).settlement())})
	dispatched := advance(t, current, 3, run.Completion{Effect: testTurn(2).EffectID(0), Outcome: must((resultEnvelope{ModelResult: callResponse(requested("hidden", "later"))}).settlement())})
	if call := must(decodeEffect(dispatched.Effects()[0].Payload())).ToolCall; call == nil || call.Call.Name != "hidden" {
		t.Fatal("a valid disclosure did not survive the rejected round")
	}
}
