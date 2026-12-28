package mistral_test

import (
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/Tangerg/scope/core/chat"
	"github.com/Tangerg/scope/core/invocation"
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
	}

	for name, toolCalls := range tests {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			model := newToolStreamModel(t, toolCalls)
			var lastErr error
			for delta, err := range model.Stream(t.Context(), newToolStreamRequest()) {
				if err != nil {
					lastErr = err
					break
				}
				if delta.FinishReason != "" {
					t.Fatalf("stream yielded a terminal delta for an unidentified tool call: %+v", delta)
				}
			}
			if lastErr == nil {
				t.Fatal("Stream yielded no error, want the unreported tool call refused")
			}
			if !errors.Is(lastErr, chat.ErrInvalidResponse) {
				t.Fatalf("Stream error = %v, want ErrInvalidResponse", lastErr)
			}
			if !strings.Contains(lastErr.Error(), "tool call 0") {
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
	for delta, err := range model.Stream(t.Context(), newToolStreamRequest()) {
		if err != nil {
			t.Fatalf("Stream: %v", err)
		}
		if delta.FinishReason != "" {
			terminal = delta
		}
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
			for delta, err := range model.Stream(t.Context(), newToolStreamRequest()) {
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

func TestStreamAcceptsRepeatedToolIdentity(t *testing.T) {
	model := newToolStreamModel(t, []string{
		`{"index":0,"id":"call-1","function":{"name":"search","arguments":"{\"q\":"}}`,
		`{"index":0,"id":"call-1","function":{"name":"search","arguments":"\"scope\"}"}}`,
	})
	var accumulated chat.ResponseAccumulator
	for delta, err := range model.Stream(t.Context(), newToolStreamRequest()) {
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

func TestStreamAdmitsOnlyFunctionToolCalls(t *testing.T) {
	for _, test := range []struct {
		name  string
		calls []string
		valid bool
	}{
		{name: "explicit function", calls: []string{`{"id":"call-1","type":"function","function":{"name":"search","arguments":"{}"}}`}, valid: true},
		{name: "documented default", calls: []string{`{"id":"call-1","function":{"name":"search","arguments":"{}"}}`}, valid: true},
		{name: "unknown kind", calls: []string{`{"id":"call-1","type":"future_nonfunction","function":{"name":"search","arguments":"{}"}}`}},
		{name: "changed kind", calls: []string{
			`{"id":"call-1","type":"function","function":{"name":"search","arguments":"{"}}`,
			`{"type":"future_nonfunction","function":{"arguments":"}"}}`,
		}},
	} {
		t.Run(test.name, func(t *testing.T) {
			model := newToolStreamModel(t, test.calls)
			response, err := chat.Collect(model.Stream(t.Context(), newToolStreamRequest()))
			if test.valid {
				if err != nil || response == nil || response.FinishReason != chat.FinishReasonToolCalls {
					t.Fatalf("tool call = %+v, %v", response, err)
				}
				return
			}
			if response != nil || !errors.Is(err, chat.ErrInvalidResponse) || invocation.ClassifyFailure(err) != invocation.FailureUnknown {
				t.Fatalf("unsupported tool type = %+v, %v", response, err)
			}
			for delta, err := range model.Stream(t.Context(), newToolStreamRequest()) {
				if err != nil {
					break
				}
				if delta.FinishReason != "" {
					t.Fatal("unsupported tool type published successful completion")
				}
			}
		})
	}
}

func newToolStreamRequest() *chat.Request {
	return &chat.Request{
		Messages: []chat.Message{chat.NewUserMessage(chat.NewTextPart("search for scope"))},
	}
}

func newToolStreamModel(t *testing.T, toolCalls []string) chat.Streamer {
	t.Helper()

	server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, _ *http.Request) {
		writer.Header().Set("Content-Type", "text/event-stream")
		for _, toolCall := range toolCalls {
			fmt.Fprintf(writer, "data: %s\n\n", fmt.Sprintf(
				`{"id":"cmpl-tools","model":"mistral-large-latest","choices":[{"index":0,`+
					`"delta":{"role":"assistant","tool_calls":[%s]},"finish_reason":null}]}`, toolCall))
		}
		fmt.Fprint(writer, "data: "+`{"id":"cmpl-tools","model":"mistral-large-latest","choices":[{"index":0,`+
			`"delta":{},"finish_reason":"tool_calls"}]}`+"\n\n")
		fmt.Fprint(writer, "data: [DONE]\n\n")
	}))
	t.Cleanup(server.Close)

	return newChatModel(t, server.URL)
}
