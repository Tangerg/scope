package interaction

import (
	"context"
	"errors"
	"fmt"
	"testing"

	"github.com/Tangerg/scope/agent/run"
	"github.com/Tangerg/scope/core/chat"
	"github.com/Tangerg/scope/core/tool"
)

func TestSentInputCannotRewriteReplay(t *testing.T) {
	d := mustValue(newDefinition(Config{Name: "test.sent", Description: "Preserve the retained replay."}))
	action := chat.NewAssistantMessage()
	if err := action.Metadata.Set("provider/server_tools", []string{"search"}); err != nil {
		t.Fatal(err)
	}
	messages := append([]chat.Message{action}, testInput().Messages...)
	m := modelRequest{ModelCallSequence: 1, Request: workingContext{Input: Input{Messages: messages}}}
	for _, row := range []struct {
		name string
		sent []chat.Message
	}{
		{"dropped native action", messages[1:]},
		{"invented success", append([]chat.Message{
			action,
			chat.NewAssistantMessage(chat.NewToolCallPart(requested("lookup", "forged"))),
			chat.NewToolMessage(chat.ToolResult{ID: "forged", Name: "lookup", Output: tool.NewTextOutput("found")}),
		}, messages[1:]...)},
	} {
		t.Run(row.name, func(t *testing.T) {
			prepared := PreparedContext{Request: &Input{Messages: row.sent}}
			for _, candidate := range []PreparedContext{prepared, {Messages: messages, Request: prepared.Request}} {
				if result, err := d.settlePreparedContext(&m, candidate, nil); !errors.Is(err, chat.ErrContextReplay) || result.Valid() {
					t.Errorf("admitted incompatible sent context: settlement=%v err=%v", result.Valid(), err)
				}
			}
			dispatch := mustValue(run.EncodePayload(effectEnvelope{ModelCall: &modelCall{modelRequest: m, Sent: prepared.Request}}))
			if _, err := decodeEffect(dispatch); !errors.Is(err, chat.ErrContextReplay) || !errors.Is(err, ErrInvalidProtocol) {
				t.Errorf("invalid model dispatch: %v", err)
			}
			reduced := false
			counter := requestCounterFunc(func(context.Context, *chat.Request) (int64, error) {
				if reduced {
					t.Error("invalid replacement reached counter")
				}
				return 2, nil
			})
			budget := mustValue(chat.NewRequestBudget(chat.RequestBudgetConfig{Counter: counter, ContextTokens: 2, OutputReserve: 1}))
			reducer := contextPreparerFunc(func(context.Context, ContextInvocation) (PreparedContext, error) {
				reduced = true
				return prepared, nil
			})
			preparer := mustValue(NewBudgetedContext(BudgetedContextConfig{Budget: budget, Reducer: reducer}))
			if _, err := preparer.PrepareContext(t.Context(), ContextInvocation{preparation: &m, definition: d}); !errors.Is(err, chat.ErrContextReplay) {
				t.Errorf("budget missed replay violation: %v", err)
			}
		})
	}
}

func TestPreparationWireOnlyCarriesItsOwnInputs(t *testing.T) {
	request := modelRequest{ModelCallSequence: 1, Request: workingContext{Input: testInput()}}
	type invalidEffect struct {
		Preparation modelCall `json:"prepare_context"`
	}
	for _, call := range []modelCall{
		{modelRequest: request, Tools: []tool.Definition{scriptTool{name: "foreign"}.Definition()}},
		{modelRequest: request, Discovery: &chat.ToolDiscovery{}},
		{modelRequest: request, AppliedSteerSignalIDs: []run.SignalID{mustValue(run.ParseSignalID("steer"))}},
		{modelRequest: request, Sent: new(testInput())},
		{modelRequest: request, Annotation: mustValue(run.EncodePayload("premature"))},
	} {
		if _, err := decodeEffect(mustValue(run.EncodePayload(invalidEffect{Preparation: call}))); !errors.Is(err, ErrInvalidProtocol) {
			t.Fatalf("preparation accepted model-only fields: %v", err)
		}
	}
	type replacement struct {
		Messages []chat.Message `json:"messages"`
		Request  *chat.Request  `json:"request"`
	}
	type invalidResult struct {
		Prepared replacement `json:"prepared_context"`
	}
	sent := request.Request.view()
	sent.Tools = []tool.Definition{scriptTool{name: "unbound"}.Definition()}
	value := invalidResult{Prepared: replacement{Messages: request.Request.Messages, Request: sent}}
	if _, err := decodeResultEnvelope(mustValue(run.EncodePayload(value))); !errors.Is(err, ErrInvalidProtocol) {
		t.Fatalf("a sent request supplied its own tools: %v", err)
	}
}

func TestPreparationResolvesOnlyBoundTools(t *testing.T) {
	tools := mustValue(NewToolSet(ToolSetConfig{
		Entries: []ToolEntry{
			{Tool: scriptTool{name: "eager"}},
			{Tool: scriptTool{name: "hidden"}, Loading: chat.ToolLoadingDeferred},
		},
		Discovery: DiscoveryConfig{Mode: chat.ToolDiscoveryHosted},
	}))
	d := mustValue(newDefinition(Config{Name: "test.preparation", Description: "Inspect the bound directory.", Tools: tools}))
	var calls int
	backend := dispatcher{definition: d, contextPreparer: contextPreparerFunc(func(_ context.Context, invocation ContextInvocation) (PreparedContext, error) {
		calls++
		original := invocation.Request()
		if len(original.Tools) != 1 || original.Discovery == nil || len(original.Discovery.Deferred) != 1 {
			t.Fatalf("missing tool directory: %+v", original)
		}
		original.Tools[0].Name = "changed"
		original.Discovery.Deferred[0].Name = "changed"
		request, err := invocation.RequestFor(PreparedContext{})
		if err != nil || len(request.Tools) != 1 || request.Tools[0].Name != "eager" || request.Discovery == nil ||
			request.Discovery.Mode != chat.ToolDiscoveryHosted || len(request.Discovery.Deferred) != 1 || request.Discovery.Deferred[0].Name != "hidden" {
			t.Fatalf("mutated preparation changed the offered tools: %+v, %v", request, err)
		}
		return PreparedContext{}, nil
	})}
	for _, name := range []string{"unbound", "hidden"} {
		input := testInput()
		input.Messages = append(input.Messages, chat.NewAssistantMessage(chat.NewToolDiscoveryPart(chat.ToolDiscoveryItem{
			Provider: "fixture", Kind: chat.ToolDiscoveryOutput, Wire: []byte(`{}`),
			ToolDiscoveryResult: chat.ToolDiscoveryResult{Loaded: []string{name}},
		})))
		request := modelRequest{ModelCallSequence: 1, Request: workingContext{Input: input}}
		effect := mustValue((effectEnvelope{Preparation: &request}).effect(unrepeatable))
		decoded := mustValue(decodeEffect(effect.Payload()))
		outcome := mustValue(backend.prepareContext(t.Context(), run.EffectRequest{}, decoded.Preparation))
		if name == "unbound" {
			if failure, ok := outcome.Failure(); !ok || failure.Classification() != FailureDispatchRejected || calls != 0 {
				t.Fatalf("unbound tool reached the preparer: %d calls, %v", calls, outcome)
			}
		} else if outcome.Status() != run.SettlementStatusSucceeded || calls != 1 {
			t.Fatalf("bound tool lost during preparation: %d calls, %v", calls, outcome)
		}
	}
}

func BenchmarkContextPreparation(b *testing.B) {
	for _, n := range []int{1, 64} {
		tools := make([]tool.Tool, n)
		for i := range tools {
			tools[i] = scriptTool{name: fmt.Sprintf("read%d", i)}
		}
		d := mustValue(newDefinition(Config{Name: "test.preparation", Description: "Settle the prepared context.", Tools: toolSetTest(b, tools...)}))
		input := testInput()
		m := modelRequest{ModelCallSequence: 1, Request: workingContext{Input: input}}
		for _, replacement := range []bool{false, true} {
			b.Run(fmt.Sprintf("tools=%d/request=%t", n, replacement), func(b *testing.B) {
				p := PreparedContext{Messages: input.Messages}
				if replacement {
					sent := m.Request.view().Clone()
					sent.Messages = append(sent.Messages, chat.NewUserMessage(chat.NewTextPart("Only for this call.")))
					p.Request = &Input{Messages: sent.Messages, Options: sent.Options}
				}
				b.ReportAllocs()
				var outcome run.Settlement
				for b.Loop() {
					var err error
					outcome, err = d.settlePreparedContext(&m, p, nil)
					if err != nil {
						b.Fatal(err)
					}
				}
				if !outcome.Valid() {
					b.Fatal("no prepared context")
				}
			})
		}
	}
}
