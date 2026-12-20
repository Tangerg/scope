package interaction

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"

	"github.com/Tangerg/scope/agent/internal/conformancetest"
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
			source := testTurn(1).EffectID(0)
			call := ModelCallIntent{Sequence: 1, Request: prepared.Request.view(), PreparedBy: source.Position()}
			ready := projectedPreparation{effect: source, sequence: 1, retained: &m.Request}
			if _, err := (&historyProjector{definition: d}).modelVisibility(call, &ready); !errors.Is(err, chat.ErrContextReplay) || !errors.Is(err, ErrInvalidProtocol) {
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

func TestPreparationAndModelDispatchOnlyCarryTheirOwnInputs(t *testing.T) {
	request := testInput()
	messages := mustValue(run.EncodePayload(request)).JSON()
	for _, op := range []operation{operationPrepare, operationModelCall} {
		fields := []string{`"tools":[]`, `"tool_discovery":{}`, fmt.Sprintf(`"sent_request":%s`, messages)}
		if op == operationPrepare {
			fields = append(fields, `"prepared_by":"1/0"`, `"applied_steer_signal_ids":["signal:steer"]`, `"annotation":"premature"`)
		}
		for _, field := range fields {
			wire := fmt.Sprintf(`{"%s":{"model_call_sequence":1,"request":%s,%s}}`, op, messages, field)
			if _, err := decodeEffect(mustValue(run.ParsePayload([]byte(wire)))); !errors.Is(err, ErrInvalidProtocol) {
				t.Fatalf("%s admitted a foreign field: %s", op, field)
			}
		}
	}
	type replacement struct {
		Messages []chat.Message `json:"messages"`
		Request  *chat.Request  `json:"request"`
	}
	type invalidResult struct {
		Prepared replacement `json:"prepared_context"`
	}
	sent := request.view()
	sent.Tools = []tool.Definition{scriptTool{name: "unbound"}.Definition()}
	value := invalidResult{Prepared: replacement{Messages: request.Messages, Request: sent}}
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

func TestModelEffectFitsWhenRetainedAndTemporaryRequestsEachFit(t *testing.T) {
	retained := strings.Repeat("r", 64<<10)
	temporary := strings.Repeat("t", 64<<10)
	runtime := conformancetest.Runtime(t, run.Config{TreeLimits: run.TreeLimits{MaxRecordBytes: run.NewQuota(96 << 10)}})
	program := compileTest(t, runtime, Config{
		Revision: "one-shot",
		ContextPreparer: contextPreparerFunc(func(_ context.Context, invocation ContextInvocation) (PreparedContext, error) {
			if invocation.Request().Messages[0].Text() != retained {
				return PreparedContext{}, errors.New("preparation lost the original request")
			}
			return PreparedContext{Request: &Input{Messages: []chat.Message{chat.NewUserMessage(chat.NewTextPart(temporary))}}}, nil
		}),
		Model: CallModel(chat.ModelFunc(func(_ context.Context, request *chat.Request) (*chat.Response, error) {
			if len(request.Messages) != 1 || request.Messages[0].Text() != temporary {
				return nil, errors.New("wrong one-time request")
			}
			return finalResponse("done"), nil
		})),
	})
	handle := mustValue(runtime.Start(t.Context(), program, run.StartRequest[Input]{
		ID:    run.StartID{Scope: "test", Key: "one-shot"},
		Input: Input{Messages: []chat.Message{chat.NewUserMessage(chat.NewTextPart(retained))}},
	}))
	if awaitOutput(t, handle).ModelResponse.Text() != "done" {
		t.Fatal("missing final answer")
	}
	log := mustValue(runtime.History(t.Context(), handle.ID()))
	if err := runtime.Restorable(t.Context(), program, log); err != nil {
		t.Fatal(err)
	}
	intents := loggedIntents(log)
	if len(intents) != 2 {
		t.Fatalf("got %d effects", len(intents))
	}
	call := mustValue(DecodeDispatchIntent(intents[1].Effect)).(ModelCallIntent)
	if call.PreparedBy != intents[0].ID.Position() || len(call.Request.Messages) != 1 || call.Request.Messages[0].Text() != temporary {
		t.Fatal("model intent did not identify the applied request")
	}
}

func TestOneTimeRequestInheritsExactlyItsRetainedDisclosures(t *testing.T) {
	tools := mustValue(NewToolSet(ToolSetConfig{Entries: []ToolEntry{
		{Tool: scriptTool{name: "lookup", discover: discoveryFromSearch}},
		{Tool: scriptTool{name: "hidden", invoke: func(context.Context, tool.Invocation) (tool.Result, error) {
			return tool.Result{Output: tool.NewTextOutput("found")}, nil
		}}, Loading: chat.ToolLoadingDeferred},
	}}))
	runtime := conformancetest.Runtime(t, run.Config{CheckpointInterval: 1})
	program := compileTest(t, runtime, Config{
		Revision: "retained", Tools: tools, MaxModelCalls: run.NewQuota(2),
		ContextPreparer: contextPreparerFunc(func(_ context.Context, invocation ContextInvocation) (PreparedContext, error) {
			if invocation.Sequence() == 1 {
				return PreparedContext{Request: &Input{Messages: []chat.Message{chat.NewUserMessage(chat.NewTextPart("once"))}}}, nil
			}
			return PreparedContext{}, nil
		}),
		Model: CallModel(chat.ModelFunc(func(_ context.Context, request *chat.Request) (*chat.Response, error) {
			if len(request.Tools) != 2 || request.Tools[1].Name != "hidden" {
				return nil, errors.New("missing retained tool")
			}
			if len(request.Messages) == 1 && request.Messages[0].Text() == "once" {
				return callResponse(requested("hidden", "call")), nil
			}
			if len(request.Messages) != 5 || request.Messages[0].Text() != "work" {
				return nil, errors.New("one-time request changed the retained context")
			}
			return finalResponse("done"), nil
		})),
	})
	handle := mustValue(runtime.Start(t.Context(), program, run.StartRequest[Input]{
		ID: run.StartID{Scope: "test", Key: "retained"}, Input: searchHistory(1),
	}))
	if awaitOutput(t, handle).ModelResponse.Text() != "done" {
		t.Fatal("missing final answer")
	}
	log := mustValue(runtime.History(t.Context(), handle.ID()))
	if err := runtime.Restorable(t.Context(), program, log); err != nil {
		t.Fatal(err)
	}
	intents := loggedIntents(log)
	if len(intents) != 5 {
		t.Fatalf("got %d effects", len(intents))
	}
	projection := mustValue(NewHistoryProjection(program))
	for index, entry := range log.Entries {
		if settled, ok := entry.Record.(run.EffectSettled); ok && settled.ID == intents[0].ID {
			prefix := log
			prefix.Entries = prefix.Entries[:index+1]
			if results := mustValue(projection.SettledResults(prefix)); len(results) != 0 {
				t.Fatal("preparation alone produced a tool round")
			}
		}
	}
	for _, view := range []*HistoryProjection{projection, mustValue(NewHistoryProjection(program))} {
		rounds := mustValue(view.SettledResults(log))
		if len(rounds) != 1 || !rounds[0].Complete() || rounds[0].Entries()[0].Reference != intents[2].ID {
			t.Fatal("missing tool attribution after applying the one-time request")
		}
	}
	for _, test := range []struct {
		name   string
		change func(*ModelCallIntent)
	}{
		{"missing disclosure source", func(m *ModelCallIntent) { m.PreparedBy = run.EffectPosition{} }},
		{"future preparation", func(m *ModelCallIntent) { m.PreparedBy = intents[3].ID.Position() }},
		{"different sequence", func(m *ModelCallIntent) { m.Sequence++ }},
		{"tool omitted from offer", func(m *ModelCallIntent) { m.Request.Tools = m.Request.Tools[:1] }},
	} {
		t.Run(test.name, func(t *testing.T) {
			call := mustValue(DecodeDispatchIntent(intents[1].Effect)).(ModelCallIntent)
			test.change(&call)
			replacement := mustValue((effectEnvelope{ModelCall: &call}).effect(unrepeatable))
			assertProjectionRejection(t, program, replaceLoggedEffect(t, log, intents[1].ID, replacement))
		})
	}
}
