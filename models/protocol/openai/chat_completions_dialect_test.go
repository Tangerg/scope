package openai_test

import (
	"context"
	jsonv2 "encoding/json/v2"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/Tangerg/scope/core/chat"
	openaiprotocol "github.com/Tangerg/scope/models/protocol/openai"
)

type textReasoningDialectCase struct {
	name            string
	dialect         openaiprotocol.DialectConfig
	responseField   string
	wantReplayField string
	withToolCall    bool
}

func TestChatCompletionsOwnsDialectPolicy(t *testing.T) {
	for _, change := range []struct {
		name   string
		mutate func(*float64, []openaiprotocol.ChatOption)
	}{
		{"temperature limit", func(limit *float64, _ []openaiprotocol.ChatOption) { *limit = 0.1 }},
		{"ignored option", func(_ *float64, ignored []openaiprotocol.ChatOption) {
			ignored[0] = openaiprotocol.ChatOptionTemperature
		}},
	} {
		t.Run(change.name, func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
				var body struct {
					Temperature *float64 `json:"temperature"`
				}
				if err := jsonv2.UnmarshalRead(request.Body, &body); err != nil {
					t.Error(err)
				}
				if body.Temperature == nil || *body.Temperature != 0.5 {
					t.Errorf("temperature = %v, want 0.5", body.Temperature)
				}
				writer.Header().Set("Content-Type", "text/event-stream")
				fmt.Fprint(writer, "data: {\"id\":\"chat-1\",\"model\":\"model\",\"choices\":[{\"index\":0,\"finish_reason\":\"stop\",\"delta\":{\"role\":\"assistant\",\"content\":\"ok\"}}]}\n\ndata: [DONE]\n\n")
			}))
			t.Cleanup(server.Close)
			limit := 1.0
			ignored := []openaiprotocol.ChatOption{openaiprotocol.ChatOptionFrequencyPenalty}
			dialect := openaiprotocol.DialectConfig{Provider: "test", TokenLimitField: openaiprotocol.TokenLimitMaxTokens, MaxTemperature: &limit, IgnoredOptions: ignored}
			var models [2]*openaiprotocol.ChatCompletions
			for index := range models {
				model, err := openaiprotocol.NewChatCompletions(t.Context(), openaiprotocol.ChatModelConfig{
					APIKey: "test-key", BaseURL: server.URL, DefaultOptions: chat.Options{Model: "model"},
				}, dialect)
				if err != nil {
					t.Fatal(err)
				}
				models[index] = model
			}
			change.mutate(&limit, ignored)
			request := &chat.Request{Messages: []chat.Message{chat.NewUserMessage(chat.NewTextPart("hello"))}, Options: chat.Options{Temperature: new(0.5)}}
			for index, model := range models {
				response, err := model.Call(t.Context(), request)
				if err != nil || response.Text() != "ok" {
					t.Fatalf("model %d after caller mutation: response = %#v, error = %v", index, response, err)
				}
			}
		})
	}
}

func TestTextReasoningDialects(t *testing.T) {
	tests := []textReasoningDialectCase{
		{name: "reasoning_content output only", dialect: newTextReasoningDialect(t, openaiprotocol.TextReasoningConfig{Fields: []openaiprotocol.TextReasoningField{openaiprotocol.TextReasoningContent}, Replay: openaiprotocol.TextReasoningReplayNever}), responseField: "reasoning_content"},
		{name: "reasoning_content full replay", dialect: newTextReasoningDialect(t, openaiprotocol.TextReasoningConfig{Fields: []openaiprotocol.TextReasoningField{openaiprotocol.TextReasoningContent}, Replay: openaiprotocol.TextReasoningReplayAlways}), responseField: "reasoning_content", wantReplayField: "reasoning_content"},
		{name: "reasoning_content tool replay", dialect: newTextReasoningDialect(t, openaiprotocol.TextReasoningConfig{Fields: []openaiprotocol.TextReasoningField{openaiprotocol.TextReasoningContent}, Replay: openaiprotocol.TextReasoningReplayWithToolCalls}), responseField: "reasoning_content", wantReplayField: "reasoning_content", withToolCall: true},
		{name: "reasoning output only", dialect: newTextReasoningDialect(t, openaiprotocol.TextReasoningConfig{Fields: []openaiprotocol.TextReasoningField{openaiprotocol.TextReasoning}, Replay: openaiprotocol.TextReasoningReplayNever}), responseField: "reasoning"},
		{name: "reasoning full replay", dialect: newTextReasoningDialect(t, openaiprotocol.TextReasoningConfig{Fields: []openaiprotocol.TextReasoningField{openaiprotocol.TextReasoning}, Replay: openaiprotocol.TextReasoningReplayAlways}), responseField: "reasoning", wantReplayField: "reasoning"},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			testTextReasoningDialect(t, test)
		})
	}
}

func testTextReasoningDialect(t *testing.T, test textReasoningDialectCase) {
	t.Helper()
	var requestBody struct {
		Messages []map[string]any `json:"messages"`
	}
	server := newTextReasoningServer(t, test.responseField, &requestBody)
	t.Cleanup(server.Close)

	adapter, err := openaiprotocol.NewChatCompletions(t.Context(), openaiprotocol.ChatModelConfig{
		APIKey:         "test-key",
		DefaultOptions: chat.Options{Model: "provider-model"},
		BaseURL:        server.URL,
	}, test.dialect)
	if err != nil {
		t.Fatalf("NewChatCompletions: %v", err)
	}
	field := openaiprotocol.TextReasoningContent
	if test.responseField == "reasoning" {
		field = openaiprotocol.TextReasoning
	}
	priorReasoning, err := openaiprotocol.NewTextReasoningPart("test", field, "prior reasoning")
	if err != nil {
		t.Fatalf("NewTextReasoningPart: %v", err)
	}
	assistantParts := []chat.Part{priorReasoning, chat.NewTextPart("prior answer")}
	if test.withToolCall {
		assistantParts = append(assistantParts, chat.NewToolCallPart(chat.ToolCall{ID: "call-1", Name: "lookup", Arguments: `{}`}))
	}
	response, err := adapter.Call(t.Context(), &chat.Request{Messages: []chat.Message{
		chat.NewUserMessage(chat.NewTextPart("first")),
		chat.NewAssistantMessage(assistantParts...),
		chat.NewUserMessage(chat.NewTextPart("second")),
	}})
	if err != nil {
		t.Fatalf("Call: %v", err)
	}

	assertTextReasoningReplay(t, requestBody.Messages[1], test.wantReplayField)
	parts := response.Message.Parts
	if len(parts) != 2 || parts[0].Kind != chat.PartReasoning || parts[0].Text != "fresh reasoning" || parts[1].Text != "answer" {
		t.Fatalf("response parts = %#v", parts)
	}
}

func newTextReasoningServer(t *testing.T, responseField string, requestBody any) *httptest.Server {
	t.Helper()
	return httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		if err := jsonv2.UnmarshalRead(request.Body, requestBody); err != nil {
			t.Errorf("decode request: %v", err)
			http.Error(writer, "invalid request", http.StatusBadRequest)
			return
		}
		writer.Header().Set("Content-Type", "text/event-stream")
		response := map[string]any{
			"id": "chat-1", "model": "provider-model",
			"choices": []any{map[string]any{
				"index": 0, "finish_reason": "stop",
				"delta": map[string]any{"role": "assistant", "content": "answer", responseField: "fresh reasoning"},
			}},
		}
		payload, err := jsonv2.Marshal(response)
		if err != nil {
			t.Errorf("encode response: %v", err)
		}
		fmt.Fprintf(writer, "data: %s\n\ndata: [DONE]\n\n", payload)
	}))
}

func assertTextReasoningReplay(t *testing.T, assistant map[string]any, wantField string) {
	t.Helper()
	for _, field := range []string{"reasoning", "reasoning_content"} {
		value, found := assistant[field]
		if field == wantField && (!found || value != "prior reasoning") {
			t.Errorf("request %s = %#v/%v; want prior reasoning", field, value, found)
		}
		if field != wantField && found {
			t.Errorf("unexpected request field %s = %#v", field, value)
		}
	}
}

func TestChatTokenLimitFieldMatchesProtocol(t *testing.T) {
	tests := []struct {
		name      string
		construct func(context.Context, openaiprotocol.ChatModelConfig) (*openaiprotocol.ChatCompletions, error)
		wantField string
	}{
		{name: "native", construct: func(ctx context.Context, config openaiprotocol.ChatModelConfig) (*openaiprotocol.ChatCompletions, error) {
			return openaiprotocol.NewChatCompletions(ctx, config, testChatDialect())
		}, wantField: "max_completion_tokens"},
		{
			name: "compatible",
			construct: func(ctx context.Context, config openaiprotocol.ChatModelConfig) (*openaiprotocol.ChatCompletions, error) {
				return openaiprotocol.NewChatCompletions(ctx, config, openaiprotocol.DialectConfig{Provider: "test", TokenLimitField: openaiprotocol.TokenLimitMaxTokens})
			},
			wantField: "max_tokens",
		},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			var body map[string]any
			server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
				if err := jsonv2.UnmarshalRead(request.Body, &body); err != nil {
					t.Errorf("decode request: %v", err)
					http.Error(writer, "invalid request", http.StatusBadRequest)
					return
				}
				writer.Header().Set("Content-Type", "text/event-stream")
				fmt.Fprint(writer, "data: {\"id\":\"chat-1\",\"model\":\"model\",\"choices\":[{\"index\":0,\"finish_reason\":\"stop\",\"delta\":{\"role\":\"assistant\",\"content\":\"ok\"}}]}\n\ndata: [DONE]\n\n")
			}))
			t.Cleanup(server.Close)

			maxTokens := int64(321)
			adapter, err := test.construct(t.Context(), openaiprotocol.ChatModelConfig{
				APIKey: "test-key",
				DefaultOptions: chat.Options{
					Model:           "model",
					MaxOutputTokens: &maxTokens,
				},
				BaseURL: server.URL,
			})
			if err != nil {
				t.Fatalf("construct: %v", err)
			}
			if _, err := adapter.Call(t.Context(), &chat.Request{Messages: []chat.Message{
				chat.NewUserMessage(chat.NewTextPart("hello")),
			}}); err != nil {
				t.Fatalf("Call: %v", err)
			}
			if body[test.wantField] != float64(maxTokens) {
				t.Fatalf("%s = %#v; want %d", test.wantField, body[test.wantField], maxTokens)
			}
			otherField := "max_tokens"
			if test.wantField == otherField {
				otherField = "max_completion_tokens"
			}
			if _, found := body[otherField]; found {
				t.Fatalf("unexpected %s in request: %#v", otherField, body)
			}
		})
	}
}

func TestDialectRequiresAnExplicitTokenLimitField(t *testing.T) {
	dialect := openaiprotocol.DialectConfig{Provider: "test"}
	if err := dialect.Validate(); err == nil {
		t.Fatal("Dialect.Validate accepted an implicit token limit field")
	}
	if openaiprotocol.TokenLimitField("").Valid() {
		t.Fatal("zero TokenLimitField is valid")
	}
}

func newTextReasoningDialect(t *testing.T, config openaiprotocol.TextReasoningConfig) openaiprotocol.DialectConfig {
	t.Helper()
	dialect := openaiprotocol.DialectConfig{Provider: "test", TokenLimitField: openaiprotocol.TokenLimitMaxTokens, Reasoning: config}
	if err := dialect.Validate(); err != nil {
		t.Fatal(err)
	}
	return dialect
}
