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
			prepared := PreparedContext{Messages: messages, Request: &Input{Messages: row.sent}}
			if result, err := d.settlePreparedContext(&m, prepared, nil); !errors.Is(err, chat.ErrContextReplay) || result.Valid() {
				t.Errorf("admitted incompatible sent context: settlement=%v err=%v", result.Valid(), err)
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
		{modelRequest: request, Sent: new(testInput())},
		{modelRequest: request, Annotation: mustValue(run.EncodePayload("premature"))},
	} {
		if _, err := decodeEffect(mustValue(run.EncodePayload(invalidEffect{Preparation: call}))); !errors.Is(err, ErrInvalidProtocol) {
			t.Fatalf("preparation accepted an outcome: %v", err)
		}
	}
	type replacement struct {
		Messages []chat.Message `json:"messages"`
		Request  *chat.Request  `json:"request"`
	}
	type invalidResult struct {
		Prepared replacement `json:"prepared_context"`
	}
	sent := request.request()
	sent.Tools = []tool.Definition{scriptTool{name: "unbound"}.Definition()}
	value := invalidResult{Prepared: replacement{Messages: request.Request.Messages, Request: sent}}
	if _, err := decodeResultEnvelope(mustValue(run.EncodePayload(value))); !errors.Is(err, ErrInvalidProtocol) {
		t.Fatalf("a sent request supplied its own tools: %v", err)
	}
}

func TestCounterCannotReviseRetainedContext(t *testing.T) {
	original := testInput()
	m := modelRequest{ModelCallSequence: 1, Request: workingContext{Input: original}}
	invocation := ContextInvocation{preparation: &m}
	counter := requestCounterFunc(func(_ context.Context, inspected *chat.Request) (int64, error) {
		inspected.Messages[0] = chat.NewUserMessage(chat.NewTextPart("counter rewrite"))
		return 1, nil
	})
	budget := mustValue(chat.NewRequestBudget(chat.RequestBudgetConfig{Counter: counter, ContextTokens: 2, OutputReserve: 1}))
	preparer := mustValue(NewBudgetedContext(BudgetedContextConfig{Budget: budget}))
	prepared := mustValue(preparer.PrepareContext(t.Context(), invocation))
	if got := prepared.Messages[0].Text(); got != "work" {
		t.Fatalf("counter changed retained input to %q", got)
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
		m := modelRequest{ModelCallSequence: 1, Request: workingContext{Input: input}, Tools: d.modelDefinitions(nil)}
		for _, replacement := range []bool{false, true} {
			b.Run(fmt.Sprintf("tools=%d/request=%t", n, replacement), func(b *testing.B) {
				p := PreparedContext{Messages: input.Messages}
				if replacement {
					sent := m.request()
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
