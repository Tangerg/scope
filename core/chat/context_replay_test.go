package chat_test

import (
	"errors"
	"fmt"
	"slices"
	"strconv"
	"testing"

	"github.com/Tangerg/scope/core/chat"
	"github.com/Tangerg/scope/core/tool"
)

func BenchmarkContextReplay(b *testing.B) {
	for _, row := range []struct {
		rounds int
		calls  int
		native bool
	}{{4, 1, false}, {128, 1, false}, {8, 16, false}, {16, 1, true}, {128, 0, false}} {
		b.Run(fmt.Sprintf("rounds=%d/calls=%d/native=%t", row.rounds, row.calls, row.native), func(b *testing.B) {
			var original, replacement []chat.Message
			for i := range row.rounds {
				prompt := chat.NewUserMessage(chat.NewTextPart("read the next record"))
				proposal := chat.NewAssistantMessage(chat.NewTextPart("checking"))
				if row.native {
					if err := proposal.Metadata.Set("provider/action", i); err != nil {
						b.Fatal(err)
					}
				}
				var results []chat.ToolResult
				for j := range row.calls {
					id := strconv.Itoa(j)
					proposal.Parts = append(proposal.Parts, chat.NewToolCallPart(chat.ToolCall{ID: id, Name: "read", Arguments: fmt.Sprintf("{\"page\":%d}", i)}))
					results = append(results, chat.ToolResult{ID: id, Name: "read", Output: tool.NewTextOutput("record contents")})
				}
				round := []chat.Message{prompt, proposal}
				if row.calls > 0 {
					round = append(round, chat.NewToolMessage(results...))
				}
				original = append(original, round...)
				if row.native || i >= row.rounds/2 {
					for _, m := range round {
						replacement = append(replacement, m.Clone())
					}
				}
			}
			b.ReportAllocs()
			for b.Loop() {
				if err := chat.ValidateContextReplacement(original, replacement, false); err != nil {
					b.Fatal(err)
				}
			}
		})
	}
}

func TestContextReplayPreservesExchangeBoundaries(t *testing.T) {
	call := func(id string) chat.Part {
		return chat.NewToolCallPart(chat.ToolCall{ID: id, Name: "read", Arguments: "{}"})
	}
	result := func(id string, failed bool) chat.ToolResult {
		return chat.ToolResult{ID: id, Name: "read", IsError: failed, Output: tool.NewTextOutput("record")}
	}
	a := chat.NewAssistantMessage(call("a"))
	b := chat.NewAssistantMessage(call("b"))
	both := chat.NewAssistantMessage(call("a"), call("b"))
	ra := chat.NewToolMessage(result("a", false))
	rb := chat.NewToolMessage(result("b", false))
	failed := chat.NewToolMessage(result("a", true))
	successes := chat.NewToolMessage(result("a", false), result("b", false))
	spliced := chat.NewToolMessage(result("b", false), result("a", true))
	history := []chat.Message{both, successes, a, failed}
	for _, kept := range [][]chat.Message{
		{a, ra}, {b, rb}, {a, failed}, {both, ra, rb, a, failed},
	} {
		if err := chat.ValidateContextReplacement(history, kept, false); err != nil {
			t.Errorf("dropping complete ordinary pairs: %v", err)
		}
	}
	for _, tc := range []struct {
		name                  string
		original, replacement []chat.Message
	}{
		{"cross-round result", history, []chat.Message{both, spliced}},
		{"merged proposals", []chat.Message{a, ra, b, rb, a, failed}, []chat.Message{both, rb, failed}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if err := chat.ValidateContextReplacement(tc.original, tc.replacement, false); !errors.Is(err, chat.ErrContextReplay) {
				t.Fatalf("admitted fabricated exchange: %v", err)
			}
		})
	}
}

func TestReplayRetainsEvidenceForDisclosures(t *testing.T) {
	proposed := chat.NewAssistantMessage(chat.NewToolCallPart(chat.ToolCall{ID: "lookup", Name: "lookup", Arguments: "{}"}))
	result := chat.ToolResult{ID: "lookup", Name: "lookup", Output: tool.NewTextOutput("read, write"),
		Discovery: &chat.ToolDiscoveryResult{Loaded: []string{"read", "write"}}}
	history := []chat.Message{proposed, chat.NewToolMessage(result)}
	if err := chat.ValidateContextReplacement(history, nil, false); err != nil {
		t.Fatalf("dropping a whole portable search: %v", err)
	}
	if err := chat.ValidateContextReplacement(history, nil, true); !errors.Is(err, chat.ErrContextReplay) {
		t.Fatalf("dropped native search result: %v", err)
	}
	for _, edit := range []struct {
		name   string
		change func(*chat.ToolResult)
	}{
		{"output", func(r *chat.ToolResult) { r.Output = tool.NewTextOutput("no matches") }},
		{"names", func(r *chat.ToolResult) { r.Discovery.Loaded = []string{"write", "read"} }},
		{"absence", func(r *chat.ToolResult) { r.Discovery = nil }},
	} {
		t.Run(edit.name, func(t *testing.T) {
			changed := result.Clone()
			edit.change(&changed)
			if err := chat.ValidateContextReplacement(history, []chat.Message{proposed, chat.NewToolMessage(changed)}, false); !errors.Is(err, chat.ErrContextReplay) {
				t.Fatalf("edited disclosure: %v", err)
			}
		})
	}
}

func TestReducibleToolResultsRespectsWholeMessagesAndIssuingProposal(t *testing.T) {
	proposal := func(id string) chat.Part {
		return chat.NewToolCallPart(chat.ToolCall{ID: id, Name: "read", Arguments: "{}"})
	}
	answer := func(id string) chat.ToolResult {
		return chat.ToolResult{ID: id, Name: "read", Output: tool.NewTextOutput("full")}
	}
	signed := chat.NewToolMessage(answer("a"), answer("b"))
	if err := signed.Parts[0].Metadata.Set("provider/receipt", "issued"); err != nil {
		t.Fatal(err)
	}
	messages := []chat.Message{
		chat.NewAssistantMessage(proposal("a"), proposal("b")), signed,
		chat.NewAssistantMessage(chat.NewReasoningPart("need evidence", []byte("state")), proposal("a"), proposal("b")),
		chat.NewToolMessage(answer("b")), chat.NewToolMessage(answer("a")),
		chat.NewAssistantMessage(proposal("a"), proposal("b")), chat.NewToolMessage(answer("b"), answer("a")),
	}
	request := (&chat.Request{Messages: messages}).Clone()
	var visited []string
	for result, err := range request.ReducibleToolResults() {
		if err != nil {
			t.Fatal(err)
		}
		visited = append(visited, result.ID)
		result.Output = tool.NewTextOutput("short")
	}
	if !slices.Equal(visited, []string{"b", "a"}) {
		t.Fatalf("reducible results: %v", visited)
	}
	if err := chat.ValidateContextReplacement(messages, request.Messages, false); err != nil {
		t.Fatalf("reducer broke replay: %v", err)
	}
	request.Messages[3].Parts[0].ToolResult.Output = tool.NewTextOutput("short")
	if err := chat.ValidateContextReplacement(messages, request.Messages, false); !errors.Is(err, chat.ErrContextReplay) {
		t.Fatalf("rewrote native result: %v", err)
	}
}

func TestReplayChecksBothSidesAndStopsIterationAtACallerBoundary(t *testing.T) {
	call := chat.NewAssistantMessage(chat.NewToolCallPart(chat.ToolCall{ID: "1", Name: "lookup"}))
	result := chat.NewToolMessage(chat.ToolResult{ID: "1", Name: "lookup"})
	for _, invalid := range [][]chat.Message{
		{call}, {result}, {call, result, result}, {call, chat.NewUserMessage(chat.NewTextPart("interrupt")), result},
		{chat.NewAssistantMessage(chat.Part{Kind: chat.PartToolCall})},
		{call, chat.NewToolMessage(chat.ToolResult{ID: "1", Name: "lookup", Discovery: &chat.ToolDiscoveryResult{}, IsError: true})},
	} {
		if err := chat.ValidateContextReplacement(invalid, nil, false); !errors.Is(err, chat.ErrContextReplay) {
			t.Errorf("invalid source: %v", err)
		}
		if err := chat.ValidateContextReplacement(nil, invalid, false); !errors.Is(err, chat.ErrContextReplay) {
			t.Errorf("invalid replacement: %v", err)
		}
	}
	request := chat.Request{Messages: []chat.Message{call, result, result}}
	count := 0
	for value, err := range request.ReducibleToolResults() {
		if err != nil || value.ID != "1" {
			t.Fatalf("first result = %v, %v", value, err)
		}
		count++
		break
	}
	if count != 1 {
		t.Fatalf("visited %d results", count)
	}
}
