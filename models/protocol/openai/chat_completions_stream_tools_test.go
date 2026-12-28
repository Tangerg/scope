package openai_test

import (
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/Tangerg/scope/core/chat"
	openaiprotocol "github.com/Tangerg/scope/models/protocol/openai"
)

func TestStreamRefusesAToolCallItNeverIdentified(t *testing.T) {
	t.Parallel()

	tests := map[string][]string{
		"arguments without id or name": {
			`{"index":0,"function":{"arguments":"{\"q\":\"scope\"}"}}`,
		},
		"name but no id": {
			`{"index":0,"function":{"name":"search","arguments":"{\"q\":\"scope\"}"}}`,
		},
		"id but no name": {
			`{"index":0,"id":"call-1","function":{"arguments":"{\"q\":\"scope\"}"}}`,
		},
		"one identified and one not": {
			`{"index":0,"id":"call-1","type":"function","function":{"name":"search","arguments":"{}"}}`,
			`{"index":1,"function":{"arguments":"{\"q\":\"scope\"}"}}`,
		},
	}

	for name, toolDeltas := range tests {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			model := newToolStreamModel(t, toolDeltas)
			var lastErr error
			deltas := 0
			for delta, err := range model.Stream(t.Context(), newToolStreamRequest(t)) {
				if err != nil {
					lastErr = err
					break
				}
				if delta.FinishReason != "" {
					t.Fatalf("stream yielded a terminal delta for an unidentified tool call: %+v", delta)
				}
				deltas++
			}
			if lastErr == nil {
				t.Fatalf("Stream yielded %d deltas and no error, want the unreported tool call refused", deltas)
			}
			if !errors.Is(lastErr, chat.ErrInvalidResponse) {
				t.Fatalf("Stream error = %v, want ErrInvalidResponse", lastErr)
			}
			if !strings.Contains(lastErr.Error(), "tool_calls[") {
				t.Fatalf("Stream error = %v, want an error naming the tool index", lastErr)
			}
		})
	}
}

func TestStreamAcceptsAToolCallIdentifiedAfterItsArguments(t *testing.T) {
	t.Parallel()

	model := newToolStreamModel(t, []string{
		`{"index":0,"function":{"arguments":"{\"q\":"}}`,
		`{"index":0,"id":"call-1","type":"function","function":{"name":"search","arguments":"\"scope\"}"}}`,
	})

	var terminal *chat.ResponseDelta
	for delta, err := range model.Stream(t.Context(), newToolStreamRequest(t)) {
		if err != nil {
			t.Fatalf("Stream: %v", err)
		}
		terminal = delta
	}
	if terminal == nil || terminal.FinishReason != chat.FinishReasonToolCalls {
		t.Fatalf("terminal delta = %+v, want a tool_calls finish", terminal)
	}
}

func TestStreamRejectsCompetingToolIdentities(t *testing.T) {
	t.Parallel()
	for name, conflicting := range map[string]string{
		"changed id":   `{"index":0,"id":"call-2","function":{"name":"search","arguments":"{}"}}`,
		"changed name": `{"index":0,"id":"call-1","function":{"name":"delete","arguments":"{}"}}`,
		"reused id":    `{"index":1,"id":"call-1","function":{"name":"search","arguments":"{}"}}`,
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			model := newToolStreamModel(t, []string{
				`{"index":0,"id":"call-1","function":{"name":"search","arguments":"{}"}}`, conflicting,
			})
			var lastErr error
			for delta, err := range model.Stream(t.Context(), newToolStreamRequest(t)) {
				if err != nil {
					lastErr = err
					break
				}
				if delta.FinishReason != "" {
					t.Fatal("completed a stream with competing tool identities")
				}
			}
			if !errors.Is(lastErr, chat.ErrInvalidResponse) {
				t.Fatalf("Stream error = %v, want ErrInvalidResponse", lastErr)
			}
		})
	}
}

func TestStreamReportsAnUnsupportedToolType(t *testing.T) {
	t.Parallel()
	model := newToolStreamModel(t, []string{`{"index":0,"id":"call-1","type":"custom","custom":{"name":"search","input":"query"}}`})
	if response, err := chat.Collect(model.Stream(t.Context(), newToolStreamRequest(t))); response != nil || !errors.Is(err, errors.ErrUnsupported) {
		t.Fatalf("Stream() = %#v, %v, want %v", response, err, errors.ErrUnsupported)
	}
}

func TestStreamAcceptsRepeatedToolIdentity(t *testing.T) {
	model := newToolStreamModel(t, []string{
		`{"index":0,"id":"call-1","function":{"name":"search","arguments":"{\"q\":"}}`,
		`{"index":0,"id":"call-1","function":{"name":"search","arguments":"\"scope\"}"}}`,
	})
	var accumulated chat.ResponseAccumulator
	for delta, err := range model.Stream(t.Context(), newToolStreamRequest(t)) {
		if err != nil {
			t.Fatal(err)
		}
		if err := accumulated.Add(delta); err != nil {
			t.Fatal(err)
		}
	}
	response, err := accumulated.Response()
	if err != nil {
		t.Fatal(err)
	}
	parts := response.Message.Parts
	if len(parts) != 1 || parts[0].ToolCall.Arguments != `{"q":"scope"}` {
		t.Fatalf("tool fragments = %#v", parts)
	}
}

func newToolStreamRequest(t *testing.T) *chat.Request {
	t.Helper()
	return &chat.Request{
		Messages: []chat.Message{chat.NewUserMessage(chat.NewTextPart("search for scope"))},
		Options:  chat.Options{Model: "gpt-5.2"},
	}
}

func newToolStreamModel(t *testing.T, toolDeltas []string) chat.Streamer {
	t.Helper()

	server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, _ *http.Request) {
		writer.Header().Set("Content-Type", "text/event-stream")
		for _, toolDelta := range toolDeltas {
			fmt.Fprintf(writer, "data: %s\n\n", fmt.Sprintf(
				`{"id":"chatcmpl-tools","object":"chat.completion.chunk","created":1770000001,"model":"gpt-5.2",`+
					`"choices":[{"index":0,"delta":{"tool_calls":[%s]}}]}`, toolDelta))
		}
		fmt.Fprint(writer, "data: "+`{"id":"chatcmpl-tools","object":"chat.completion.chunk","created":1770000001,"model":"gpt-5.2",`+
			`"choices":[{"index":0,"delta":{},"finish_reason":"tool_calls"}]}`+"\n\n")
		fmt.Fprint(writer, "data: [DONE]\n\n")
	}))
	t.Cleanup(server.Close)

	adapter, err := openaiprotocol.NewChatCompletions(t.Context(), openaiprotocol.ChatModelConfig{
		APIKey:         "test-key",
		BaseURL:        server.URL,
		DefaultOptions: chat.Options{Model: "gpt-5.2"},
	}, testChatDialect(),
	)
	if err != nil {
		t.Fatalf("NewChatCompletions: %v", err)
	}
	return adapter
}
