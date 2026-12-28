package anthropic_test

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/Tangerg/scope/core/chat"
	"github.com/Tangerg/scope/core/modeltest"
	anthropicprotocol "github.com/Tangerg/scope/models/protocol/anthropic"
)

func TestChat_BehaviorConformance(t *testing.T) {
	streamCase := func(t *testing.T) modeltest.StreamBehaviorCase {
		t.Helper()
		server, lifecycle := modeltest.NewBlockingServer(t, writeAnthropicBehaviorChunk)
		return modeltest.StreamBehaviorCase{Streamer: newAnthropicBehaviorChat(t, server.URL), Lifecycle: lifecycle}
	}
	modeltest.RunChatBehaviorContract(t, modeltest.ChatBehaviorContract{
		Request: newProtocolChatRequest,
		CallCancellation: func(t *testing.T) modeltest.CallBehaviorCase {
			t.Helper()
			server, lifecycle := modeltest.NewBlockingServer(t, nil)
			return modeltest.CallBehaviorCase{Model: newAnthropicBehaviorChat(t, server.URL), Lifecycle: lifecycle}
		},
		StreamCancellation: streamCase,
		EarlyStop:          streamCase,
		FirstError: func(t *testing.T) chat.Streamer {
			t.Helper()
			server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
				writer.Header().Set("Content-Type", "text/event-stream")
				writeAnthropicBehaviorStart(writer)
				writeAnthropicBehaviorEvent(writer, "content_block_delta", `{"type":"content_block_delta","index":0,"delta":{"type":"text_delta","text":"before"}}`)
				fmt.Fprint(writer, "event: content_block_delta\ndata: {\n\n")
				writeAnthropicBehaviorEvent(writer, "content_block_delta", `{"type":"content_block_delta","index":0,"delta":{"type":"text_delta","text":"after"}}`)
			}))
			t.Cleanup(server.Close)
			return newAnthropicBehaviorChat(t, server.URL)
		},
	})
}

func newAnthropicBehaviorChat(t *testing.T, baseURL string) *anthropicprotocol.Messages {
	t.Helper()
	adapter, err := anthropicprotocol.NewMessages(t.Context(), anthropicprotocol.MessagesConfig{
		APIKey:         "test-key",
		DefaultOptions: chat.Options{Model: "claude-opus-4-6"},
		BaseURL:        baseURL,
	}, testMessagesDialect(),
	)
	if err != nil {
		t.Fatalf("NewMessages: %v", err)
	}
	return adapter
}

func writeAnthropicBehaviorChunk(writer http.ResponseWriter) {
	writer.Header().Set("Content-Type", "text/event-stream")
	writeAnthropicBehaviorStart(writer)
	writeAnthropicBehaviorEvent(writer, "content_block_delta", `{"type":"content_block_delta","index":0,"delta":{"type":"text_delta","text":"ready"}}`)
	writer.(http.Flusher).Flush()
}

func writeAnthropicBehaviorStart(writer http.ResponseWriter) {
	writeAnthropicBehaviorEvent(writer, "message_start", `{"type":"message_start","message":{"id":"msg-behavior","type":"message","role":"assistant","model":"claude-test","content":[],"usage":{"input_tokens":1,"output_tokens":0}}}`)
	writeAnthropicBehaviorEvent(writer, "content_block_start", `{"type":"content_block_start","index":0,"content_block":{"type":"text","text":""}}`)
}

func writeAnthropicBehaviorEvent(writer http.ResponseWriter, eventName, data string) {
	fmt.Fprintf(writer, "event: %s\ndata: %s\n\n", eventName, data)
}
