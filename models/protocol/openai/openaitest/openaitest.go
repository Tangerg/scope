// Package openaitest serves the streaming protocol of OpenAI to tests.
package openaitest

import (
	jsonv2 "encoding/json/v2"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/Tangerg/scope/core/chat"
	"github.com/Tangerg/scope/core/modeltest"
)

// ChatCompletionsServer serves chunks as one stream that ends with [DONE]. The
// caller closes the server.
func ChatCompletionsServer(chunks []string) *httptest.Server {
	events := make([]modeltest.SSEEvent, 0, len(chunks)+1)
	for _, chunk := range chunks {
		events = append(events, modeltest.SSEEvent{Data: chunk})
	}
	return modeltest.SSEServer(append(events, modeltest.SSEEvent{Data: "[DONE]"}))
}

// RunUsageContract checks that a model asks for token usage, which OpenAI
// streams only on request.
func RunUsageContract(t *testing.T, create func(baseURL string) (chat.Model, error)) {
	t.Helper()
	server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		var body struct {
			StreamOptions struct {
				IncludeUsage bool `json:"include_usage"`
			} `json:"stream_options"`
		}
		if err := jsonv2.UnmarshalRead(request.Body, &body); err != nil {
			t.Error(err)
		}
		writer.Header().Set("Content-Type", "text/event-stream")
		stream := "data: " + `{"id":"response","model":"model","choices":[{"index":0,"delta":{"content":"answer"},"finish_reason":"stop"}]}` + "\n\n"
		if body.StreamOptions.IncludeUsage {
			stream += "data: " + `{"id":"response","model":"model","choices":[],"usage":{"prompt_tokens":8,"completion_tokens":4,"total_tokens":12}}` + "\n\n"
		}
		_, _ = io.WriteString(writer, stream+"data: [DONE]\n\n")
	}))
	defer server.Close()
	model, err := create(server.URL)
	if err != nil {
		t.Fatal(err)
	}
	response, err := model.Call(t.Context(), &chat.Request{Messages: []chat.Message{chat.NewUserMessage(chat.NewTextPart("question"))}})
	if err != nil {
		t.Fatal(err)
	}
	if usage := response.Metadata.Usage; usage == nil || usage.InputTokens != 8 || usage.OutputTokens != 4 {
		t.Fatalf("usage = %+v, want 8 input and 4 output tokens", usage)
	}
}
