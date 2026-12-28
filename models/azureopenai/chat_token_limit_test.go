package azureopenai_test

import (
	jsonv2 "encoding/json/v2"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/Tangerg/scope/core/chat"
	"github.com/Tangerg/scope/models/azureopenai"
)

func TestChatSendsTheDocumentedTokenLimitField(t *testing.T) {
	t.Parallel()

	bodies := make(chan map[string]any, 1)
	server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		var body map[string]any
		if err := jsonv2.UnmarshalRead(request.Body, &body); err != nil {
			t.Errorf("decode request: %v", err)
			http.Error(writer, "bad request", http.StatusBadRequest)
			return
		}
		bodies <- body
		writer.Header().Set("Content-Type", "text/event-stream")
		fmt.Fprintf(writer, "data: %s\n\ndata: [DONE]\n\n", `{"id":"c","model":"m","choices":[{"index":0,"finish_reason":"stop","delta":{"role":"assistant","content":"hi"}}],"usage":{},"object":"chat.completion.chunk"}`)
	}))
	t.Cleanup(server.Close)

	limit := int64(64)
	model, err := azureopenai.NewChatCompletions(t.Context(), azureopenai.ChatCompletionsConfig{
		Config: azureopenai.Config{
			APIKey:  "test-key",
			BaseURL: server.URL + "/openai/v1/",
		},
		DefaultOptions: chat.Options{Model: "gpt-5"},
	})
	if err != nil {
		t.Fatalf("NewChatCompletions: %v", err)
	}
	if _, err := model.Call(t.Context(), &chat.Request{
		Messages: []chat.Message{chat.NewUserMessage(chat.NewTextPart("hi"))},
		Options:  chat.Options{MaxOutputTokens: &limit},
	}); err != nil {
		t.Fatalf("Call: %v", err)
	}

	body := <-bodies
	if _, present := body["max_tokens"]; present {
		t.Errorf("request carries max_tokens, which this provider documents against")
	}
	value, present := body["max_completion_tokens"]
	if !present {
		t.Fatalf("request carries no max_completion_tokens; body = %v", body)
	}
	if number, ok := value.(float64); !ok || int64(number) != limit {
		t.Fatalf("max_completion_tokens = %v, want %d", value, limit)
	}
}
