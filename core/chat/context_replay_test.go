package chat_test

import (
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"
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

func TestReplayCannotSkipPartiallyMatchedNativeExchange(t *testing.T) {
	proposal := chat.NewAssistantMessage(
		chat.NewToolCallPart(chat.ToolCall{ID: "a", Name: "read"}),
		chat.NewToolCallPart(chat.ToolCall{ID: "b", Name: "read"}),
	)
	signed := chat.NewToolMessage(chat.ToolResult{ID: "a", Name: "read"})
	if err := signed.Metadata.Set("provider/receipt", "issued"); err != nil {
		t.Fatal(err)
	}
	ok := chat.NewToolMessage(chat.ToolResult{ID: "b", Name: "read"})
	failed := chat.NewToolMessage(chat.ToolResult{ID: "b", Name: "read", IsError: true})
	history := []chat.Message{proposal, signed, ok, proposal, signed, failed}
	if err := chat.ValidateContextReplacement(history, history[3:], false); !errors.Is(err, chat.ErrContextReplay) {
		t.Fatalf("dropped the first signed reply on a partial match: %v", err)
	}
}

func TestReplayKeepsWhatASearchDisclosedButNotItsText(t *testing.T) {
	search := chat.NewAssistantMessage(chat.NewToolCallPart(chat.ToolCall{ID: "search", Name: chat.ToolSearchName, Arguments: "{}"}))
	found := chat.ToolResult{ID: "search", Name: chat.ToolSearchName, Output: tool.NewTextOutput("read, write"),
		Discovery: &chat.ToolDiscoveryResult{Loaded: []string{"read", "write"}}}
	history := []chat.Message{search, chat.NewToolMessage(found)}
	edited := func(change func(*chat.ToolResult)) []chat.Message {
		result := found.Clone()
		change(&result)
		return []chat.Message{search, chat.NewToolMessage(result)}
	}
	shortened := edited(func(r *chat.ToolResult) { r.Output = tool.NewTextOutput("two tools") })
	for _, tc := range []struct {
		name                string
		replacement         []chat.Message
		portable, forVendor bool
	}{
		{"kept", history, true, true},
		{"dropped", nil, true, false},
		{"shortened", shortened, true, false},
		{"reordered names", edited(func(r *chat.ToolResult) { r.Discovery.Loaded = []string{"write", "read"} }), false, false},
		{"withdrawn names", edited(func(r *chat.ToolResult) { r.Discovery = nil }), false, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			for native, legal := range map[bool]bool{false: tc.portable, true: tc.forVendor} {
				err := chat.ValidateContextReplacement(history, tc.replacement, native)
				if legal && err != nil || !legal && !errors.Is(err, chat.ErrContextReplay) {
					t.Errorf("native discovery %t: %v, want legal %t", native, err, legal)
				}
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

func TestReplayAcceptsEquivalentServerAction(t *testing.T) {
	action := chat.NewAssistantMessage()
	if err := action.Metadata.Set("provider/action", "done"); err != nil {
		t.Fatal(err)
	}
	copyOfAction := action.Clone()
	copyOfAction.Parts = []chat.Part{}
	if err := chat.ValidateContextReplacement([]chat.Message{action}, []chat.Message{copyOfAction}, true); err != nil {
		t.Fatalf("equivalent server action: %v", err)
	}
	if err := copyOfAction.Metadata.Set("provider/action", "forged"); err != nil {
		t.Fatal(err)
	}
	if err := chat.ValidateContextReplacement([]chat.Message{action}, []chat.Message{copyOfAction}, true); !errors.Is(err, chat.ErrContextReplay) {
		t.Fatalf("changed server action: %v", err)
	}
}

func TestReplayRefusesAMalformedNativeRecord(t *testing.T) {
	malformed := []chat.Message{
		chat.NewAssistantMessage(chat.NewReasoningPart("need a record", []byte("state")), chat.NewToolCallPart(chat.ToolCall{ID: "a", Name: "read"})),
		chat.NewToolMessage(chat.ToolResult{ID: "a", Name: "read", Output: tool.NewTextOutput("\xff")}),
	}
	for name, original := range map[string][]chat.Message{"introduced": nil, "retained": malformed} {
		if err := chat.ValidateContextReplacement(original, malformed, false); !errors.Is(err, chat.ErrContextReplay) || !errors.Is(err, tool.ErrInvalidOutput) {
			t.Errorf("%s result: %v", name, err)
		}
	}
	badSignature := []chat.Message{chat.NewAssistantMessage(chat.NewReasoningPart("\xff", []byte("state")))}
	if err := chat.ValidateContextReplacement(badSignature, badSignature, true); !errors.Is(err, chat.ErrInvalidMessage) {
		t.Errorf("malformed signed message: %v", err)
	}
	request := chat.Request{Messages: malformed}
	var visited int
	for result, err := range request.ReducibleToolResults() {
		visited++
		if result != nil || !errors.Is(err, chat.ErrContextReplay) || !errors.Is(err, tool.ErrInvalidOutput) {
			t.Fatalf("reduced a malformed native exchange: %v, %v", result, err)
		}
	}
	if visited != 1 {
		t.Fatalf("got %d results, want one error", visited)
	}
}

func TestADisclosureIsReducibleUntilTheVendorHoldsIt(t *testing.T) {
	proposal := chat.NewAssistantMessage(
		chat.NewToolCallPart(chat.ToolCall{ID: "a", Name: "read"}),
		chat.NewToolCallPart(chat.ToolCall{ID: "b", Name: chat.ToolSearchName}),
	)
	answers := chat.NewToolMessage(
		chat.ToolResult{ID: "a", Name: "read", Output: tool.NewTextOutput("record")},
		chat.ToolResult{ID: "b", Name: chat.ToolSearchName, Output: tool.NewTextOutput("write"), Discovery: &chat.ToolDiscoveryResult{Loaded: []string{"write"}}},
	)
	for _, tc := range []struct {
		name      string
		discovery *chat.ToolDiscovery
		want      []string
	}{
		{"function calls", nil, []string{"a", "b"}},
		{"native search", deferredRequest().Discovery, nil},
	} {
		request := chat.Request{Messages: []chat.Message{proposal, answers}, Discovery: tc.discovery}
		var reducible []string
		for result, err := range request.ReducibleToolResults() {
			if err != nil {
				t.Fatal(err)
			}
			reducible = append(reducible, result.ID)
		}
		if !slices.Equal(reducible, tc.want) {
			t.Errorf("%s: reducible %v, want %v", tc.name, reducible, tc.want)
		}
	}
}

func BenchmarkReplaySignedHistory(b *testing.B) {
	var request chat.Request
	signature := []byte(strings.Repeat("s", 64<<10))
	for range 4 {
		request.Messages = append(request.Messages,
			chat.NewAssistantMessage(chat.NewReasoningPart("reason", signature), chat.NewToolCallPart(chat.ToolCall{ID: "a", Name: "read"})),
			chat.NewToolMessage(chat.ToolResult{ID: "a", Name: "read", Output: tool.NewTextOutput("answer")}))
	}
	for _, snapshot := range []struct {
		name     string
		messages []chat.Message
	}{{"retained", request.Messages}, {"cloned", request.Clone().Messages}} {
		b.Run(snapshot.name, func(b *testing.B) {
			b.ReportAllocs()
			for b.Loop() {
				if err := chat.ValidateContextReplacement(request.Messages, snapshot.messages, true); err != nil {
					b.Fatal(err)
				}
			}
		})
	}
	b.Run("reducible", func(b *testing.B) {
		b.ReportAllocs()
		for b.Loop() {
			for result, err := range request.ReducibleToolResults() {
				b.Fatal(result, err)
			}
		}
	})
}
