package anthropic

import (
	"encoding/json/jsontext"
	jsonv2 "encoding/json/v2"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/Tangerg/scope/jsonschema"

	"github.com/Tangerg/scope/core/chat"
	"github.com/Tangerg/scope/core/tool"
)

const (
	nativeSearchStart       = `{"type":"content_block_start","index":0,"content_block":{"type":"server_tool_use","id":"srv_lookup","name":"tool_search_tool_bm25"}}`
	nativeSearchInput       = `{"type":"content_block_delta","index":0,"delta":{"type":"input_json_delta","partial_json":"{\"query\":\"weather\"}"}}`
	nativeSearchLoad        = `{"type":"content_block_start","index":1,"content_block":{"type":"tool_search_tool_result","tool_use_id":"srv_lookup","content":{"type":"tool_search_tool_search_result","tool_references":[{"type":"tool_reference","tool_name":"lookup"}]}}}`
	nativeLookup            = `{"type":"content_block_start","index":2,"content_block":{"type":"tool_use","id":"tool_lookup","name":"lookup","input":{}}}`
	nativeClientSearch      = `{"type":"content_block_start","index":0,"content_block":{"type":"tool_use","id":"local_search","name":"tool_search","input":{}}}`
	nativeClientSearchInput = `{"type":"content_block_delta","index":0,"delta":{"type":"input_json_delta","partial_json":"{\"query\":\"weather\"}"}}`
)

func TestMessagesDiscoveryReplaysHostedAndClientResults(t *testing.T) {
	for _, mode := range []chat.ToolDiscoveryMode{chat.ToolDiscoveryHosted, chat.ToolDiscoveryClient} {
		t.Run(string(mode), func(t *testing.T) {
			hosted := mode == chat.ToolDiscoveryHosted
			if hosted {
				testMessagesDiscovery(t, mode, []string{nativeSearchStart, nativeSearchInput, closeDiscoveryBlock(0), nativeSearchLoad, closeDiscoveryBlock(1), nativeLookup, closeDiscoveryBlock(2)})
			} else {
				testMessagesDiscovery(t, mode, []string{nativeClientSearch, nativeClientSearchInput, closeDiscoveryBlock(0)})
			}
		})
	}
}

func testMessagesDiscovery(t *testing.T, mode chat.ToolDiscoveryMode, events []string) {
	t.Helper()
	var requests atomic.Int32
	model := discoveryMessages(t, func(w http.ResponseWriter, request *http.Request) {
		var wire struct {
			Tools []struct {
				Type     string `json:"type"`
				Name     string `json:"name"`
				Deferred bool   `json:"defer_loading"`
			} `json:"tools"`
			Messages []struct {
				Content []map[string]any `json:"content"`
			} `json:"messages"`
		}
		if err := jsonv2.UnmarshalRead(request.Body, &wire); err != nil {
			t.Error(err)
		}
		if len(wire.Tools) != 2 || !slices.ContainsFunc(wire.Tools, func(entry struct {
			Type     string `json:"type"`
			Name     string `json:"name"`
			Deferred bool   `json:"defer_loading"`
		}) bool {
			return entry.Name == "lookup" && entry.Deferred
		}) {
			t.Errorf("tool declarations = %+v", wire.Tools)
		}
		if requests.Add(1) == 1 {
			writeDiscoveryStream(w, "tool_use", events)
			return
		}
		if len(wire.Messages) != 3 {
			t.Errorf("replayed messages = %+v", wire.Messages)
		} else if mode == chat.ToolDiscoveryHosted {
			assistant := wire.Messages[1].Content
			if len(assistant) != 3 || assistant[0]["id"] != "srv_lookup" || assistant[1]["type"] != "tool_search_tool_result" || assistant[2]["id"] != "tool_lookup" || wire.Messages[2].Content[0]["tool_use_id"] != "tool_lookup" {
				t.Errorf("hosted replay = %+v", wire.Messages[1:])
			}
		} else {
			result := wire.Messages[2].Content[0]
			refs, ok := result["content"].([]any)
			if result["tool_use_id"] != "local_search" || !ok || len(refs) != 1 || refs[0].(map[string]any)["tool_name"] != "lookup" {
				t.Errorf("client references = %+v", result)
			}
		}
		if mode == chat.ToolDiscoveryClient {
			writeDiscoveryStream(w, "tool_use", []string{strings.Replace(nativeLookup, `"index":2`, `"index":0`, 1), closeDiscoveryBlock(0)})
		} else {
			writeDiscoveryStream(w, "end_turn", []string{`{"type":"content_block_start","index":0,"content_block":{"type":"text","text":"verified"}}`, closeDiscoveryBlock(0)})
		}
	})
	request := anthropicDiscoveryRequest(mode)
	response, err := model.Call(t.Context(), request)
	if err != nil {
		t.Fatal(err)
	}
	calls := response.Message.ToolCalls()
	if len(calls) != 1 {
		t.Fatalf("unexpected calls = %+v", calls)
	}
	result := chat.ToolResult{ID: calls[0].ID, Name: calls[0].Name, Output: tool.NewTextOutput("found")}
	if mode == chat.ToolDiscoveryHosted {
		if calls[0].Name != "lookup" || !slices.Equal(response.Message.Parts[1].Discovery.Loaded, []string{"lookup"}) {
			t.Fatalf("unexpected ordered discovery = %+v", response.Message.Parts)
		}
	} else {
		if calls[0].Name != chat.ToolSearchName {
			t.Fatalf("client search call = %+v", calls)
		}
		result.Discovery = &chat.ToolDiscoveryResult{Loaded: []string{"lookup"}}
	}
	request.Messages = append(request.Messages, *response.Message, chat.NewToolMessage(result))
	response, err = model.Call(t.Context(), request)
	if err != nil {
		t.Fatal(err)
	}
	if mode == chat.ToolDiscoveryHosted && response.Text() != "verified" || mode == chat.ToolDiscoveryClient && response.Message.ToolCalls()[0].Name != "lookup" {
		t.Fatalf("continuation output = %+v", response)
	}
}

func TestMessagesDiscoveryRejectsImpossibleResponses(t *testing.T) {
	search := []string{nativeSearchStart, nativeSearchInput, closeDiscoveryBlock(0)}
	for _, row := range []struct {
		name, finish string
		events       []string
	}{
		{"call before its disclosure", "tool_use", slices.Concat(search, []string{nativeLookup, closeDiscoveryBlock(2), nativeSearchLoad, closeDiscoveryBlock(1)})},
		{"undeclared tool", "tool_use", slices.Concat(search, []string{strings.Replace(nativeSearchLoad, `"lookup"`, `"invented"`, 1), closeDiscoveryBlock(1)})},
		{"finished with an open search", "end_turn", search},
	} {
		model := discoveryMessages(t, func(w http.ResponseWriter, _ *http.Request) { writeDiscoveryStream(w, row.finish, row.events) })
		if response, err := model.Call(t.Context(), anthropicDiscoveryRequest(chat.ToolDiscoveryHosted)); response != nil || !errors.Is(err, chat.ErrInvalidResponse) {
			t.Errorf("%s returned %+v, %v", row.name, response, err)
		}
	}
}

func TestMessagesAnswersAnOpenSearchInTheNextResponse(t *testing.T) {
	var requests atomic.Int32
	model := discoveryMessages(t, func(w http.ResponseWriter, _ *http.Request) {
		if requests.Add(1) == 1 {
			writeDiscoveryStream(w, "tool_use", []string{
				nativeSearchStart, nativeSearchInput, closeDiscoveryBlock(0),
				`{"type":"content_block_start","index":1,"content_block":{"type":"tool_use","id":"tool_clock","name":"clock","input":{}}}`, closeDiscoveryBlock(1),
			})
			return
		}
		writeDiscoveryStream(w, "tool_use", []string{
			strings.Replace(nativeSearchLoad, `"index":1`, `"index":0`, 1), closeDiscoveryBlock(0),
			strings.Replace(nativeLookup, `"index":2`, `"index":1`, 1), closeDiscoveryBlock(1),
		})
	})
	request := anthropicDiscoveryRequest(chat.ToolDiscoveryHosted)
	request.Tools = []tool.Definition{{Name: "clock", InputSchema: jsonschema.MustParse([]byte(`{"type":"object"}`))}}
	response, err := model.Call(t.Context(), request)
	if err != nil {
		t.Fatal(err)
	}
	if calls := response.Message.ToolCalls(); len(calls) != 1 || calls[0].Name != "clock" || response.FinishReason != chat.FinishReasonToolCalls {
		t.Fatalf("a search beside a client call = %+v", response)
	}
	request.Messages = append(request.Messages, *response.Message, chat.NewToolMessage(chat.ToolResult{ID: "tool_clock", Name: "clock", Output: tool.NewTextOutput("noon")}))
	response, err = model.Call(t.Context(), request)
	if err != nil {
		t.Fatal(err)
	}
	if parts := response.Message.Parts; len(parts) != 2 || !slices.Equal(parts[0].Discovery.Loaded, []string{"lookup"}) || parts[1].ToolCall.Name != "lookup" {
		t.Fatalf("the answer to the open search = %+v", parts)
	}
}

func TestMessagesReplaysASearchAfterItsToolsChanged(t *testing.T) {
	const call = `{"type":"server_tool_use","id":"srv","name":"tool_search_tool_bm25","input":{"query":"weather"}}`
	found := func(names ...string) string {
		references := make([]string, len(names))
		for i, name := range names {
			references[i] = fmt.Sprintf(`{"type":"tool_reference","tool_name":%q}`, name)
		}
		return `{"type":"tool_search_tool_result","tool_use_id":"srv","content":{"type":"tool_search_tool_search_result","tool_references":[` + strings.Join(references, ",") + `]}}`
	}
	loaded := chat.ToolDiscoveryResult{Loaded: []string{"lookup", "archive"}}
	archive := chat.NewToolCallPart(chat.ToolCall{ID: "call", Name: "archive", Arguments: "{}"})
	archived := chat.NewToolMessage(chat.ToolResult{ID: "call", Name: "archive", Output: tool.NewTextOutput("archived")})
	hosted := []chat.Message{chat.NewAssistantMessage(
		chat.NewToolDiscoveryPart(chat.ToolDiscoveryItem{Provider: Provider, Kind: chat.ToolDiscoveryCall, Wire: []byte(call)}),
		chat.NewToolDiscoveryPart(chat.ToolDiscoveryItem{Provider: Provider, Kind: chat.ToolDiscoveryOutput, Wire: []byte(found("lookup", "archive")), ToolDiscoveryResult: loaded}),
		archive,
	), archived}
	client := []chat.Message{
		chat.NewAssistantMessage(chat.NewToolCallPart(chat.ToolCall{ID: "search", Name: chat.ToolSearchName, Arguments: "{}"})),
		chat.NewToolMessage(chat.ToolResult{ID: "search", Name: chat.ToolSearchName, Output: tool.NewTextOutput("lookup, archive"), Discovery: &loaded}),
		chat.NewAssistantMessage(archive), archived,
	}
	for _, row := range []struct {
		name    string
		mode    chat.ToolDiscoveryMode
		offered []string
		history []chat.Message
		want    string
	}{
		{"hosted, unchanged", chat.ToolDiscoveryHosted, []string{"lookup", "archive"}, hosted, found("lookup", "archive")},
		{"hosted, one tool left", chat.ToolDiscoveryHosted, []string{"lookup"}, hosted, found("lookup")},
		{"hosted, search withdrawn", "", nil, hosted, found()},
		{"client, one tool left", chat.ToolDiscoveryClient, []string{"lookup"}, client, `{"type":"tool_result","tool_use_id":"search","is_error":false,"content":[{"type":"tool_reference","tool_name":"lookup"}]}`},
		{"client, every tool left", chat.ToolDiscoveryClient, []string{"other"}, client, `{"type":"tool_result","tool_use_id":"search","is_error":false,"content":[{"type":"text","text":"No matching tools."}]}`},
	} {
		t.Run(row.name, func(t *testing.T) {
			var sent []jsontext.Value
			model := discoveryMessages(t, func(w http.ResponseWriter, r *http.Request) {
				var body struct {
					Messages []struct {
						Content []jsontext.Value `json:"content"`
					} `json:"messages"`
				}
				if err := jsonv2.UnmarshalRead(r.Body, &body); err != nil {
					t.Error(err)
				}
				for _, message := range body.Messages[1:] {
					sent = append(sent, message.Content...)
				}
				writeDiscoveryStream(w, "end_turn", []string{`{"type":"content_block_start","index":0,"content_block":{"type":"text","text":"noted"}}`, closeDiscoveryBlock(0)})
			})
			object := jsonschema.MustParse([]byte(`{"type":"object"}`))
			request := &chat.Request{Messages: slices.Concat([]chat.Message{chat.NewUserMessage(chat.NewTextPart("Find the weather."))}, row.history)}
			if row.mode != "" {
				request.Discovery = &chat.ToolDiscovery{Mode: row.mode}
				for _, name := range row.offered {
					request.Discovery.Deferred = append(request.Discovery.Deferred, tool.Definition{Name: name, InputSchema: object})
				}
			}
			if row.mode == chat.ToolDiscoveryClient {
				request.Tools = []tool.Definition{{Name: chat.ToolSearchName, InputSchema: object}}
			}
			if _, err := model.Call(t.Context(), request); err != nil {
				t.Fatal(err)
			}
			if len(sent) != 4 {
				t.Fatalf("replayed blocks = %s", sent)
			}
			want := jsontext.Value(row.want)
			if err := errors.Join(sent[1].Canonicalize(), want.Canonicalize()); err != nil || string(sent[1]) != string(want) {
				t.Errorf("search result = %s, want %s: %v", sent[1], want, err)
			}
			if !strings.Contains(string(sent[2]), `"name":"archive"`) {
				t.Errorf("a past call lost its tool: %s", sent[2])
			}
		})
	}
}

func TestMessagesRefusesASearchItCannotReplay(t *testing.T) {
	search := chat.NewAssistantMessage(chat.NewToolCallPart(chat.ToolCall{ID: "search", Name: chat.ToolSearchName, Arguments: "{}"}))
	result := chat.NewToolMessage(chat.ToolResult{ID: "search", Name: chat.ToolSearchName, Output: tool.NewTextOutput("nothing")})
	for _, row := range []struct {
		name    string
		mode    chat.ToolDiscoveryMode
		history []chat.Message
		want    error
	}{
		{"issued by another provider", chat.ToolDiscoveryHosted, []chat.Message{chat.NewAssistantMessage(
			chat.NewToolDiscoveryPart(chat.ToolDiscoveryItem{Provider: "another", Kind: chat.ToolDiscoveryCall, Wire: []byte(`{"type":"server_tool_use"}`)}),
		)}, errors.ErrUnsupported},
		{"result without a search", chat.ToolDiscoveryClient, []chat.Message{result}, chat.ErrInvalidRequest},
		{"result without a disclosure", chat.ToolDiscoveryClient, []chat.Message{search, result}, chat.ErrInvalidRequest},
		{"search without a result", chat.ToolDiscoveryClient, []chat.Message{search}, chat.ErrInvalidRequest},
	} {
		model := discoveryMessages(t, func(http.ResponseWriter, *http.Request) {
			t.Errorf("%s: sent a request the API cannot accept", row.name)
		})
		request := anthropicDiscoveryRequest(row.mode)
		request.Messages = append(request.Messages, row.history...)
		if _, err := model.Call(t.Context(), request); !errors.Is(err, row.want) {
			t.Errorf("%s: %v, want %v", row.name, err, row.want)
		}
	}
}

func anthropicDiscoveryRequest(mode chat.ToolDiscoveryMode) *chat.Request {
	request := &chat.Request{
		Messages:  []chat.Message{chat.NewUserMessage(chat.NewTextPart("Find the weather."))},
		Discovery: &chat.ToolDiscovery{Mode: mode, Deferred: []tool.Definition{{Name: "lookup", InputSchema: jsonschema.MustParse([]byte(`{"type":"object"}`))}}},
	}
	if mode == chat.ToolDiscoveryClient {
		request.Tools = []tool.Definition{{Name: chat.ToolSearchName, InputSchema: jsonschema.MustParse([]byte(`{"type":"object","properties":{"query":{"type":"string"}}}`))}}
	}
	return request
}

func discoveryMessages(t *testing.T, handler http.HandlerFunc) *Messages {
	t.Helper()
	server := httptest.NewServer(handler)
	t.Cleanup(server.Close)
	dialect := testMessagesDialect()
	dialect.NativeToolDiscovery = true
	model, err := NewMessages(t.Context(), MessagesConfig{APIKey: "fixture", BaseURL: server.URL, DefaultOptions: chat.Options{Model: "claude-test"}}, dialect)
	if err != nil {
		t.Fatal(err)
	}
	return model
}

func closeDiscoveryBlock(index int) string {
	return fmt.Sprintf(`{"type":"content_block_stop","index":%d}`, index)
}

func writeDiscoveryStream(w http.ResponseWriter, finish string, blocks []string) {
	w.Header().Set("Content-Type", "text/event-stream")
	_, _ = fmt.Fprint(w, "event: message_start\ndata: {\"type\":\"message_start\",\"message\":{\"id\":\"msg_fixture\",\"model\":\"claude-test\",\"role\":\"assistant\",\"content\":[]}}\n\n")
	for _, event := range blocks {
		eventType := strings.SplitN(event, `"`, 5)[3]
		_, _ = fmt.Fprintf(w, "event: %s\ndata: %s\n\n", eventType, event)
	}
	_, _ = fmt.Fprintf(w, "event: message_delta\ndata: {\"type\":\"message_delta\",\"delta\":{\"stop_reason\":%q}}\n\n", finish)
	_, _ = fmt.Fprint(w, "event: message_stop\ndata: {\"type\":\"message_stop\"}\n\n")
}
