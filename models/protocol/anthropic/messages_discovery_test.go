package anthropic

import (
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

func TestMessagesDiscoveryRejectsPrematureCallAndForgedReference(t *testing.T) {
	for _, events := range [][]string{
		{nativeSearchStart, nativeSearchInput, closeDiscoveryBlock(0), nativeLookup, closeDiscoveryBlock(2), nativeSearchLoad, closeDiscoveryBlock(1)},
		{nativeSearchStart, nativeSearchInput, closeDiscoveryBlock(0), strings.Replace(nativeSearchLoad, `"lookup"`, `"invented"`, 1), closeDiscoveryBlock(1)},
	} {
		model := discoveryMessages(t, func(w http.ResponseWriter, _ *http.Request) { writeDiscoveryStream(w, "tool_use", events) })
		if response, err := model.Call(t.Context(), anthropicDiscoveryRequest(chat.ToolDiscoveryHosted)); response != nil || !errors.Is(err, chat.ErrInvalidResponse) {
			t.Fatalf("invalid sequence returned %+v, %v", response, err)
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
