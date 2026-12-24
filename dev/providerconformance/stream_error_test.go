package providerconformance_test

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/Tangerg/scope/core/chat"
	"github.com/Tangerg/scope/core/invocation"
	"github.com/Tangerg/scope/httpguard"
	"github.com/Tangerg/scope/models/anthropic"
	"github.com/Tangerg/scope/models/google"
	"github.com/Tangerg/scope/models/ollama"
	"github.com/Tangerg/scope/models/openai"
)

func TestStreamErrorFailsAnUnfinishedAnswer(t *testing.T) {
	responses := func(ctx context.Context, baseURL string) (chat.Model, error) {
		return openai.NewResponses(ctx, openai.ChatModelConfig{APIKey: "test", BaseURL: baseURL, DefaultOptions: chat.Options{Model: "test"}})
	}
	const (
		responsesPart = `data: {"type":"response.output_text.delta","item_id":"m","output_index":0,"content_index":0,"delta":"half"}` + "\n\n"
		responsesRest = `data: {"type":"response.completed","response":{"id":"r","model":"test","status":"completed","output":[{"type":"message","id":"m","role":"assistant","status":"completed","content":[{"type":"output_text","text":"half","annotations":[]}]}]}}` + "\n\n"
	)
	for _, protocol := range []struct {
		name, part, rest, failure string
		create                    func(ctx context.Context, baseURL string) (chat.Model, error)
	}{
		{
			name:    "chat completions",
			part:    `data: {"id":"m","model":"test","choices":[{"index":0,"delta":{"content":"half"}}]}` + "\n\n",
			rest:    `data: {"id":"m","model":"test","choices":[{"index":0,"delta":{},"finish_reason":"stop"}]}` + "\n\n",
			failure: `data: {"error":{"message":"stopped by the provider","type":"server_error"}}` + "\n\n",
			create: func(ctx context.Context, baseURL string) (chat.Model, error) {
				return openai.NewChatCompletions(ctx, openai.ChatModelConfig{APIKey: "test", BaseURL: baseURL, DefaultOptions: chat.Options{Model: "test"}})
			},
		},
		{
			name: "responses error", part: responsesPart, rest: responsesRest, create: responses,
			failure: `data: {"type":"error","code":"server_error","message":"stopped by the provider"}` + "\n\n",
		},
		{
			name: "responses failed", part: responsesPart, rest: responsesRest, create: responses,
			failure: `data: {"type":"response.failed","response":{"id":"r","model":"test","status":"failed","error":{"code":"server_error","message":"stopped by the provider"}}}` + "\n\n",
		},
		{
			name: "messages",
			part: "event: message_start\n" + `data: {"type":"message_start","message":{"id":"m","type":"message","role":"assistant","model":"test","content":[],"usage":{"input_tokens":1,"output_tokens":1}}}` + "\n\n" +
				"event: content_block_start\n" + `data: {"type":"content_block_start","index":0,"content_block":{"type":"text","text":"half"}}` + "\n\n",
			rest: "event: content_block_stop\n" + `data: {"type":"content_block_stop","index":0}` + "\n\n" +
				"event: message_delta\n" + `data: {"type":"message_delta","delta":{"stop_reason":"end_turn"},"usage":{"output_tokens":1}}` + "\n\n" +
				"event: message_stop\n" + `data: {"type":"message_stop"}` + "\n\n",
			failure: "event: error\n" + `data: {"type":"error","error":{"type":"overloaded_error","message":"stopped by the provider"}}` + "\n\n",
			create: func(ctx context.Context, baseURL string) (chat.Model, error) {
				return anthropic.NewMessages(ctx, anthropic.MessagesConfig{APIKey: "test", BaseURL: baseURL, DefaultOptions: chat.Options{Model: "test", MaxOutputTokens: new(int64(32))}})
			},
		},
		{
			name:    "google",
			part:    `data: {"candidates":[{"index":0,"content":{"role":"model","parts":[{"text":"half"}]}}]}` + "\n\n",
			rest:    `data: {"candidates":[{"index":0,"finishReason":"STOP"}]}` + "\n\n",
			failure: `data: {"error":{"code":503,"message":"stopped by the provider","status":"UNAVAILABLE"}}` + "\n\n",
			create: func(ctx context.Context, baseURL string) (chat.Model, error) {
				return google.NewChat(ctx, google.ChatConfig{APIKey: "test", BaseURL: baseURL, DefaultOptions: chat.Options{Model: "test"}})
			},
		},
		{
			name:    "ollama",
			part:    `{"model":"test","message":{"role":"assistant","content":"half"},"done":false}` + "\n",
			rest:    `{"model":"test","message":{"role":"assistant","content":""},"done":true,"done_reason":"stop"}` + "\n",
			failure: `{"error":"stopped by the provider"}` + "\n",
			create: func(ctx context.Context, baseURL string) (chat.Model, error) {
				return ollama.NewChat(ctx, ollama.ChatConfig{BaseURL: baseURL, DefaultOptions: chat.Options{Model: "test"}})
			},
		},
	} {
		for _, test := range []struct {
			name, stream string
			want         invocation.FailureKind
		}{
			{name: "before the answer", stream: protocol.failure, want: invocation.FailureFailed},
			{name: "after a part of the answer", stream: protocol.part + protocol.failure, want: invocation.FailureFailed},
			{name: "after the whole answer", stream: protocol.part + protocol.rest + protocol.failure, want: invocation.FailureUnknown},
		} {
			t.Run(protocol.name+"/"+test.name, func(t *testing.T) {
				server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, _ *http.Request) {
					writer.Header().Set("Content-Type", "text/event-stream")
					writer.Header().Set("Request-Id", "request-1")
					_, _ = io.WriteString(writer, test.stream)
				}))
				t.Cleanup(server.Close)
				model, err := protocol.create(t.Context(), server.URL)
				if err != nil {
					t.Fatal(err)
				}
				request := &chat.Request{Messages: []chat.Message{chat.NewUserMessage(chat.NewTextPart("hello"))}}
				_, callErr := model.Call(t.Context(), request)
				var streamErr error
				for delta, err := range model.(chat.Streamer).Stream(t.Context(), request) {
					if streamErr = err; err == nil && delta.FinishReason != "" {
						t.Error("the stream ended the answer before its error")
					}
				}
				for source, err := range map[string]error{"call": callErr, "stream": streamErr} {
					if invocation.ClassifyFailure(err) != test.want {
						t.Fatalf("%s: %v, want %s", source, err, test.want)
					}
					if test.want == invocation.FailureUnknown {
						continue
					}
					stated, found := errors.AsType[*httpguard.ResponseError](err)
					if !found || stated.RequestID() != "request-1" || !strings.Contains(err.Error(), "stopped by the provider") {
						t.Fatalf("%s: %v lacks the request or the reason of the provider", source, err)
					}
				}
			})
		}
	}
}
