package anthropic_test

import (
	"encoding/json"
	jsonv2 "encoding/json/v2"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/Tangerg/scope/jsonschema"

	"github.com/Tangerg/scope/core/chat"
	"github.com/Tangerg/scope/core/content"
	"github.com/Tangerg/scope/core/media"
	"github.com/Tangerg/scope/core/modeltest"
	"github.com/Tangerg/scope/core/tool"
	anthropicprotocol "github.com/Tangerg/scope/models/protocol/anthropic"
)

func TestChat_CoreConformance(t *testing.T) {
	modeltest.RunChatContract(t, modeltest.ChatContract{
		New:              newProtocolChatModel,
		Request:          newProtocolChatRequest,
		AssertCall:       assertProtocolChatCall,
		AssertStream:     assertProtocolChatStream,
		AssertAggregated: assertProtocolChatAggregated,
	})
}

func newProtocolChatModel(t *testing.T) (chat.Model, chat.Streamer) {
	t.Helper()
	server := newProtocolChatServer(t)
	t.Cleanup(server.Close)
	adapter, err := anthropicprotocol.NewMessages(t.Context(), anthropicprotocol.MessagesConfig{
		APIKey:         "test-key",
		DefaultOptions: chat.Options{Model: "default-must-be-overridden"},
		BaseURL:        server.URL,
	}, testMessagesDialect(),
	)
	if err != nil {
		t.Fatalf("NewMessages: %v", err)
	}
	return adapter, adapter
}

func assertProtocolChatCall(t *testing.T, response *chat.Response) {
	t.Helper()
	assertProtocolChatAggregated(t, response)
}

func assertProtocolChatStream(t *testing.T, responses []*chat.ResponseDelta) {
	t.Helper()
	var text, reasoning, signature strings.Builder
	var toolIDs []string
	var citations []content.Citation
	var sawRedacted bool
	var finalUsage *chat.Usage
	for _, response := range responses {
		finalUsage = response.Metadata.Usage
		for _, part := range response.Parts {
			switch part.Kind {
			case chat.PartDeltaText:
				text.WriteString(part.Text)
			case chat.PartDeltaReasoning:
				if part.Text == "" && string(part.ReasoningState) == "opaque-stream" {
					sawRedacted = true
					continue
				}
				reasoning.WriteString(part.Text)
				signature.Write(part.ReasoningState)
			case chat.PartDeltaToolCall:
				toolIDs = append(toolIDs, part.ToolCall.ID)
			case chat.PartDeltaCitation:
				citations = append(citations, *part.Citation)
			}
		}
	}
	if text.String() != "need another lookup" || reasoning.String() != "compare evidence" || signature.String() != "sig-stream" {
		t.Errorf("stream text/reasoning/signature = %q/%q/%q", text.String(), reasoning.String(), signature.String())
	}
	if !sawRedacted {
		t.Error("stream did not preserve redacted reasoning")
	}
	if len(toolIDs) != 3 {
		t.Fatalf("tool deltas = %v", toolIDs)
	}
	if len(citations) != 1 || citations[0].Source.Value != "search-result-1" {
		t.Errorf("stream citations = %#v", citations)
	}
	for _, id := range toolIDs {
		if id != "toolu-stream" {
			t.Errorf("unstable tool ID %q", id)
		}
	}
	if finalUsage.InputTokens != 160 || finalUsage.OutputTokens != 30 || finalUsage.ReasoningTokens == nil || *finalUsage.ReasoningTokens != 10 {
		t.Errorf("final usage = %#v", finalUsage)
	}
}

func assertProtocolChatAggregated(t *testing.T, response *chat.Response) {
	t.Helper()
	if response.Metadata.ID != "msg-stream" || response.Metadata.Model != "claude-opus-4-6" {
		t.Fatalf("aggregated response = %#v", response)
	}
	if response.Message == nil || len(response.Message.Parts) != 4 || response.FinishReason != chat.FinishReasonToolCalls {
		t.Fatalf("aggregated response = %#v", response)
	}
	reasoning := response.Message.Parts[0]
	redacted := response.Message.Parts[1]
	call := response.Message.Parts[3].ToolCall
	if reasoning.Text != "compare evidence" || string(reasoning.ReasoningState) != "sig-stream" || string(redacted.ReasoningState) != "opaque-stream" || response.Message.Parts[2].Text != "need another lookup" || len(response.Message.Parts[2].Citations) != 1 ||
		call == nil || call.ID != "toolu-stream" || call.Arguments != `{"id":9}` {
		t.Errorf("aggregated parts = %#v; call = %#v", response.Message.Parts, call)
	}
	if response.Metadata.Usage.InputTokens != 160 || response.Metadata.Usage.OutputTokens != 30 {
		t.Errorf("aggregated usage = %#v", response.Metadata.Usage)
	}
}

func newProtocolChatRequest(t *testing.T) *chat.Request {
	t.Helper()
	image, err := media.NewURI("image/jpeg", "https://example.com/image.jpg")
	if err != nil {
		t.Fatalf("NewURI: %v", err)
	}
	pdf, err := media.NewBytes("application/pdf", []byte("pdf"))
	if err != nil {
		t.Fatalf("NewBytes: %v", err)
	}
	pdf.Name = "paper.pdf"

	thinking, err := anthropicprotocol.NewThinkingPart("need a lookup", []byte("sig-anthropic"))
	if err != nil {
		t.Fatalf("NewThinkingPart: %v", err)
	}
	redacted, err := anthropicprotocol.NewRedactedThinkingPart([]byte("prior-opaque-block"))
	if err != nil {
		t.Fatalf("NewRedactedThinkingPart: %v", err)
	}
	assistant := chat.NewAssistantMessage(
		redacted,
		thinking,
		chat.NewTextPart("I need one fact."),
		chat.NewToolCallPart(chat.ToolCall{ID: "toolu-1", Name: "lookup", Arguments: `{"id":7}`}),
	)

	request, err := chat.NewRequest(
		chat.NewSystemMessage("Follow policy."),
		chat.NewUserMessage(chat.NewTextPart("Read the image and PDF."), chat.NewMediaPart(image), chat.NewMediaPart(pdf)),
		assistant,
		chat.NewToolMessage(chat.ToolResult{
			ID: "toolu-1", Name: "lookup", Output: tool.NewTextOutput("not found"), IsError: true,
		}),
	)
	if err != nil {
		t.Fatalf("NewRequest: %v", err)
	}
	maxTokens := int64(2048)
	request.Options = chat.Options{
		Model:           "claude-opus-4-6",
		MaxOutputTokens: &maxTokens,
		Stop:            []string{"END"},
	}
	request.Tools = []tool.Definition{{
		Name:        "lookup",
		Description: "Look up a record",
		InputSchema: jsonschema.MustParse(json.RawMessage(`{"type":"object","properties":{"id":{"type":"integer"}}}`)),
	}}
	if err := request.Options.Extensions.Set(anthropicprotocol.RequestExtensionKey, map[string]any{
		"thinking":      map[string]any{"type": "enabled", "budget_tokens": 1024},
		"cache_control": map[string]any{"type": "ephemeral"},
	}); err != nil {
		t.Fatalf("SetExtension: %v", err)
	}
	return request
}

type protocolChatRequestBody struct {
	Model     string `json:"model"`
	MaxTokens int64  `json:"max_tokens"`
	Stream    bool   `json:"stream"`
	Thinking  struct {
		Type         string `json:"type"`
		BudgetTokens int64  `json:"budget_tokens"`
	} `json:"thinking"`
	CacheControl struct {
		Type string `json:"type"`
	} `json:"cache_control"`
	System []struct {
		Text string `json:"text"`
	} `json:"system"`
	Messages []protocolChatRequestMessage `json:"messages"`
	Tools    []struct {
		Name         string `json:"name"`
		CacheControl struct {
			Type string `json:"type"`
		} `json:"cache_control"`
	} `json:"tools"`
}

type protocolChatRequestMessage struct {
	Role    string                       `json:"role"`
	Content []protocolChatRequestContent `json:"content"`
}

type protocolChatRequestContent struct {
	Type   string `json:"type"`
	Title  string `json:"title"`
	Source struct {
		Type string `json:"type"`
		URL  string `json:"url"`
		Data string `json:"data"`
	} `json:"source"`
	CacheControl struct {
		Type string `json:"type"`
	} `json:"cache_control"`
	Signature string `json:"signature"`
	Data      string `json:"data"`
	IsError   bool   `json:"is_error"`
	ToolUseID string `json:"tool_use_id"`
}

func newProtocolChatServer(t *testing.T) *httptest.Server {
	t.Helper()
	return httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		serveProtocolChat(t, writer, request)
	}))
}

func serveProtocolChat(t *testing.T, writer http.ResponseWriter, request *http.Request) {
	t.Helper()
	var body protocolChatRequestBody
	if err := jsonv2.UnmarshalRead(request.Body, &body); err != nil {
		t.Errorf("decode request: %v", err)
		http.Error(writer, "bad request", http.StatusBadRequest)
		return
	}
	if !assertProtocolRequestEnvelope(t, request, body) {
		http.Error(writer, "unexpected request", http.StatusBadRequest)
		return
	}
	assertProtocolRequestMessages(t, body)
	if !body.Stream {
		t.Error("chat must use streaming transport")
	}
	writeProtocolChatStream(writer)
}

func assertProtocolRequestEnvelope(t *testing.T, request *http.Request, body protocolChatRequestBody) bool {
	t.Helper()
	if request.URL.Path != "/v1/messages" || request.Header.Get("Authorization") != "Bearer test-key" || request.Header.Get("anthropic-version") == "" {
		t.Errorf("request identity = %q/%q/%q", request.URL.Path, request.Header.Get("Authorization"), request.Header.Get("anthropic-version"))
	}
	if body.Model != "claude-opus-4-6" || body.MaxTokens != 2048 || len(body.System) != 1 || len(body.Messages) != 3 || len(body.Tools) != 1 {
		t.Errorf("request shape = model %q max %d system %d messages %d tools %d", body.Model, body.MaxTokens, len(body.System), len(body.Messages), len(body.Tools))
		return false
	}
	if body.Thinking.Type != "enabled" || body.Thinking.BudgetTokens != 1024 {
		t.Errorf("thinking = %#v", body.Thinking)
	}
	if body.CacheControl.Type != "ephemeral" || body.Tools[0].CacheControl.Type != "" {
		t.Errorf("cache control = top-level %q/tool %q", body.CacheControl.Type, body.Tools[0].CacheControl.Type)
	}
	return true
}

func assertProtocolRequestMessages(t *testing.T, body protocolChatRequestBody) {
	t.Helper()
	user := body.Messages[0].Content
	if len(user) != 3 || user[1].Type != "image" || user[1].Source.Type != "url" || user[1].Source.URL == "" ||
		user[2].Type != "document" || user[2].Source.Type != "base64" || user[2].Source.Data == "" || user[2].Title != "paper.pdf" {
		t.Errorf("user media blocks = %#v", user)
	}
	assistant := body.Messages[1].Content
	if len(assistant) != 4 || assistant[0].Type != "redacted_thinking" || assistant[0].Data != "prior-opaque-block" || assistant[1].Signature != "sig-anthropic" {
		t.Errorf("assistant blocks = %#v", assistant)
	}
	toolResult := body.Messages[2].Content
	if len(toolResult) != 1 || toolResult[0].Type != "tool_result" || !toolResult[0].IsError || toolResult[0].ToolUseID != "toolu-1" {
		t.Errorf("tool result = %#v", toolResult)
	}
	if toolResult[0].CacheControl.Type != "" {
		t.Errorf("tool result cache control = %q", toolResult[0].CacheControl.Type)
	}
}

func writeProtocolChatStream(writer http.ResponseWriter) {
	writer.Header().Set("Content-Type", "text/event-stream")
	events := []struct {
		name string
		data string
	}{
		{"message_start", `{"type":"message_start","message":{"id":"msg-stream","type":"message","role":"assistant","model":"claude-opus-4-6","content":[],"stop_reason":null,"stop_sequence":null,"usage":{"input_tokens":100,"output_tokens":0,"cache_read_input_tokens":40,"cache_creation_input_tokens":20}}}`},
		{"content_block_start", `{"type":"content_block_start","index":0,"content_block":{"type":"thinking","thinking":"","signature":""}}`},
		{"content_block_delta", `{"type":"content_block_delta","index":0,"delta":{"type":"thinking_delta","thinking":"compare evidence"}}`},
		{"content_block_delta", `{"type":"content_block_delta","index":0,"delta":{"type":"signature_delta","signature":"sig-stream"}}`},
		{"content_block_stop", `{"type":"content_block_stop","index":0}`},
		{"content_block_start", `{"type":"content_block_start","index":1,"content_block":{"type":"redacted_thinking","data":"opaque-stream"}}`},
		{"content_block_stop", `{"type":"content_block_stop","index":1}`},
		{"content_block_start", `{"type":"content_block_start","index":2,"content_block":{"type":"text","text":""}}`},
		{"content_block_delta", `{"type":"content_block_delta","index":2,"delta":{"type":"text_delta","text":"need another "}}`},
		{"content_block_delta", `{"type":"content_block_delta","index":2,"delta":{"type":"text_delta","text":"lookup"}}`},
		{"content_block_delta", `{"type":"content_block_delta","index":2,"delta":{"type":"citations_delta","citation":{"type":"search_result_location","cited_text":"lookup quote","end_block_index":1,"search_result_index":0,"source":"search-result-1","start_block_index":0,"title":"Lookup source"}}}`},
		{"content_block_stop", `{"type":"content_block_stop","index":2}`},
		{"content_block_start", `{"type":"content_block_start","index":3,"content_block":{"type":"tool_use","id":"toolu-stream","name":"lookup","input":{}}}`},
		{"content_block_delta", `{"type":"content_block_delta","index":3,"delta":{"type":"input_json_delta","partial_json":"{\"id\":"}}`},
		{"content_block_delta", `{"type":"content_block_delta","index":3,"delta":{"type":"input_json_delta","partial_json":"9}"}}`},
		{"content_block_stop", `{"type":"content_block_stop","index":3}`},
		{"message_delta", `{"type":"message_delta","delta":{"stop_reason":"tool_use","stop_sequence":"END"},"usage":{"output_tokens":30,"output_tokens_details":{"thinking_tokens":10}}}`},
		{"message_stop", `{"type":"message_stop"}`},
	}
	for _, event := range events {
		fmt.Fprintf(writer, "event: %s\ndata: %s\n\n", event.name, event.data)
	}
}
