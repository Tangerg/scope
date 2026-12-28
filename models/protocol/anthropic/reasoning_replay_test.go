package anthropic_test

import (
	jsonv2 "encoding/json/v2"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/Tangerg/scope/core/chat"
	anthropicprotocol "github.com/Tangerg/scope/models/protocol/anthropic"
)

func TestChat_OmitsUnsignedReasoningFromPortableHistory(t *testing.T) {
	var wireRequest struct {
		Messages []struct {
			Role    string `json:"role"`
			Content []struct {
				Type string `json:"type"`
			} `json:"content"`
		} `json:"messages"`
	}
	server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		if err := jsonv2.UnmarshalRead(request.Body, &wireRequest); err != nil {
			t.Errorf("decode request: %v", err)
			http.Error(writer, "invalid request", http.StatusBadRequest)
			return
		}
		writeProtocolChatStream(writer)
	}))
	t.Cleanup(server.Close)

	model, err := anthropicprotocol.NewMessages(t.Context(), anthropicprotocol.MessagesConfig{
		APIKey:         "test-key",
		DefaultOptions: chat.Options{Model: "claude-test"},
		BaseURL:        server.URL,
	}, testMessagesDialect(),
	)
	if err != nil {
		t.Fatalf("NewMessages: %v", err)
	}
	_, err = model.Call(t.Context(), &chat.Request{Messages: []chat.Message{
		chat.NewUserMessage(chat.NewTextPart("first")),
		chat.NewAssistantMessage(
			chat.NewReasoningPart("provider-private reasoning", nil),
			chat.NewTextPart("first answer"),
		),
		chat.NewUserMessage(chat.NewTextPart("second")),
	}})
	if err != nil {
		t.Fatalf("Call: %v", err)
	}
	if len(wireRequest.Messages) != 3 {
		t.Fatalf("wire messages = %d; want 3", len(wireRequest.Messages))
	}
	for _, block := range wireRequest.Messages[1].Content {
		if block.Type == "thinking" {
			t.Fatalf("unsigned reasoning was replayed: %#v", wireRequest.Messages[1].Content)
		}
	}
}
