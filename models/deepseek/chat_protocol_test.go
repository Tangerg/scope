package deepseek_test

import (
	"encoding/json"
	jsonv2 "encoding/json/v2"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/Tangerg/scope/jsonschema"

	"github.com/Tangerg/scope/core/chat"
	"github.com/Tangerg/scope/core/tool"
	"github.com/Tangerg/scope/models/deepseek"
	openaiprotocol "github.com/Tangerg/scope/models/protocol/openai"
)

func TestChat_ReasoningReplay(t *testing.T) {
	privateChain, err := openaiprotocol.NewTextReasoningPart("deepseek", openaiprotocol.TextReasoningContent, "private chain")
	if err != nil {
		t.Fatalf("NewTextReasoningPart: %v", err)
	}
	toolReasoning, err := openaiprotocol.NewTextReasoningPart("deepseek", openaiprotocol.TextReasoningContent, "need a tool")
	if err != nil {
		t.Fatalf("NewTextReasoningPart: %v", err)
	}
	tests := []struct {
		name              string
		messages          []chat.Message
		wantReasoningWire bool
	}{
		{
			name:              "ordinary previous turn replays reasoning when tools are enabled",
			wantReasoningWire: true,
			messages: []chat.Message{
				chat.NewUserMessage(chat.NewTextPart("first")),
				chat.NewAssistantMessage(
					privateChain,
					chat.NewTextPart("first answer"),
				),
				chat.NewUserMessage(chat.NewTextPart("second")),
			},
		},
		{
			name: "tool turn replays reasoning",
			messages: []chat.Message{
				chat.NewUserMessage(chat.NewTextPart("search")),
				chat.NewAssistantMessage(
					toolReasoning,
					chat.NewToolCallPart(chat.ToolCall{ID: "call-1", Name: "search", Arguments: `{"q":"scope"}`}),
				),
				chat.NewToolMessage(chat.ToolResult{
					ID: "call-1", Name: "search", Output: tool.NewTextOutput("found"),
				}),
			},
			wantReasoningWire: true,
		},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			var wireRequest struct {
				Messages []map[string]any `json:"messages"`
			}
			server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
				if err := jsonv2.UnmarshalRead(request.Body, &wireRequest); err != nil {
					t.Errorf("decode request: %v", err)
					http.Error(writer, "invalid request", http.StatusBadRequest)
					return
				}
				writer.Header().Set("Content-Type", "text/event-stream")
				fmt.Fprintf(writer, "data: %s\n\ndata: [DONE]\n\n", `{"id":"chat-1","model":"deepseek-v4-flash","choices":[{"index":0,"finish_reason":"stop","delta":{"role":"assistant","content":"ok"}}],"object":"chat.completion.chunk"}`)
			}))
			t.Cleanup(server.Close)

			model, err := deepseek.NewChatCompletions(t.Context(), deepseek.ChatCompletionsConfig{
				APIKey:  "test-key",
				BaseURL: server.URL,
				DefaultOptions: chat.Options{
					Model: deepseek.ModelFlash,
				},
			})
			if err != nil {
				t.Fatalf("NewChatCompletions: %v", err)
			}
			if _, err := model.Call(t.Context(), &chat.Request{Messages: test.messages, Tools: []tool.Definition{{Name: "search", InputSchema: jsonschema.MustParse(json.RawMessage(`{"type":"object"}`))}}}); err != nil {
				t.Fatalf("Call: %v", err)
			}

			assistant := findAssistantMessage(t, wireRequest.Messages)
			_, hasReasoning := assistant["reasoning_content"]
			if hasReasoning != test.wantReasoningWire {
				t.Fatalf("reasoning_content present = %v; want %v; message = %#v", hasReasoning, test.wantReasoningWire, assistant)
			}
		})
	}
}

func TestChatMapsOfficialRequestOptions(t *testing.T) {
	var body map[string]any
	server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		if err := jsonv2.UnmarshalRead(request.Body, &body); err != nil {
			t.Errorf("decode request: %v", err)
			http.Error(writer, "invalid request", http.StatusBadRequest)
			return
		}
		writer.Header().Set("Content-Type", "text/event-stream")
		fmt.Fprintf(writer, "data: %s\n\ndata: [DONE]\n\n", `{"id":"chat-1","model":"deepseek-v4-flash","choices":[{"index":0,"finish_reason":"stop","delta":{"role":"assistant","content":"ok"}}],"object":"chat.completion.chunk"}`)
	}))
	t.Cleanup(server.Close)

	model, err := deepseek.NewChatCompletions(t.Context(), deepseek.ChatCompletionsConfig{
		APIKey:         "test-key",
		BaseURL:        server.URL,
		DefaultOptions: chat.Options{Model: deepseek.ModelFlash},
	})
	if err != nil {
		t.Fatalf("NewChatCompletions: %v", err)
	}
	logProbs := true
	topLogProbs := int64(5)
	request := &chat.Request{
		Messages: []chat.Message{chat.NewUserMessage(chat.NewTextPart("Return JSON"))},
		Tools: []tool.Definition{{
			Name:        "lookup",
			Description: "Look up a record",
			InputSchema: jsonschema.MustParse(json.RawMessage(`{"type":"object","properties":{}}`)),
		}},
	}
	format, err := chat.NewOutputFormat(chat.OutputFormatJSON)
	if err != nil {
		t.Fatal(err)
	}
	request.Options.OutputFormat = &format
	request.Options.ReasoningEffort = "max"
	request.ToolChoice = &chat.ToolChoice{Mode: chat.ToolChoiceAuto}
	if err := request.Options.Extensions.Set(deepseek.RequestExtensionKey, deepseek.RequestOptions{
		LogProbs:    &logProbs,
		TopLogProbs: &topLogProbs,
		UserID:      "tenant_42-user",
	}); err != nil {
		t.Fatalf("SetExtension: %v", err)
	}
	if _, err := model.Call(t.Context(), request); err != nil {
		t.Fatalf("Call: %v", err)
	}

	if _, supplied := body["thinking"]; supplied {
		t.Fatalf("second thinking control = %#v", body)
	}
	if body["reasoning_effort"] != "max" || body["user_id"] != "tenant_42-user" {
		t.Fatalf("DeepSeek fields missing: %#v", body)
	}
	wireFormat, ok := body["response_format"].(map[string]any)
	if !ok || wireFormat["type"] != "json_object" {
		t.Fatalf("response_format = %#v", body["response_format"])
	}
	if body["tool_choice"] != "auto" {
		t.Fatalf("tool_choice = %#v", body["tool_choice"])
	}
	if body["logprobs"] != true || body["top_logprobs"] != float64(5) {
		t.Fatalf("log probability fields missing: %#v", body)
	}
}

func TestChatThinkingDisabledAllowsSampling(t *testing.T) {
	var body map[string]any
	server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		if err := jsonv2.UnmarshalRead(request.Body, &body); err != nil {
			t.Errorf("decode request: %v", err)
			http.Error(writer, "invalid request", http.StatusBadRequest)
			return
		}
		writer.Header().Set("Content-Type", "text/event-stream")
		fmt.Fprintf(writer, "data: %s\n\ndata: [DONE]\n\n", `{"id":"chat-1","model":"deepseek-v4-flash","choices":[{"index":0,"finish_reason":"stop","delta":{"role":"assistant","content":"ok"}}],"object":"chat.completion.chunk"}`)
	}))
	t.Cleanup(server.Close)

	model, err := deepseek.NewChatCompletions(t.Context(), deepseek.ChatCompletionsConfig{
		APIKey:         "test-key",
		BaseURL:        server.URL,
		DefaultOptions: chat.Options{Model: deepseek.ModelFlash},
	})
	if err != nil {
		t.Fatalf("NewChatCompletions: %v", err)
	}
	temperature := 0.7
	request := &chat.Request{
		Messages: []chat.Message{chat.NewUserMessage(chat.NewTextPart("hello"))},
		Options:  chat.Options{Temperature: &temperature, ReasoningEffort: "none"},
	}
	if _, err := model.Call(t.Context(), request); err != nil {
		t.Fatalf("Call: %v", err)
	}
	if body["temperature"] != temperature {
		t.Fatalf("temperature = %#v; want %v", body["temperature"], temperature)
	}
}

func TestChatRejectsInvalidDeepSeekOptions(t *testing.T) {
	model, err := deepseek.NewChatCompletions(t.Context(), deepseek.ChatCompletionsConfig{
		APIKey:         "test-key",
		DefaultOptions: chat.Options{Model: deepseek.ModelFlash},
	})
	if err != nil {
		t.Fatalf("NewChatCompletions: %v", err)
	}
	tests := []struct {
		name   string
		core   chat.Options
		choice *chat.ToolChoice
		tools  []tool.Definition
		want   string
	}{
		{name: "ignored temperature", core: chat.Options{Temperature: new(0.5)}, want: "temperature has no effect"},
		{name: "ignored presence penalty", core: chat.Options{PresencePenalty: new(0.5)}, want: "ignores presence_penalty"},
		{name: "ignored frequency penalty", core: chat.Options{FrequencyPenalty: new(0.5)}, want: "ignores frequency_penalty"},
		{
			name:   "missing named tool",
			choice: &chat.ToolChoice{Mode: chat.ToolChoiceNamed, Name: "missing"},
			tools:  []tool.Definition{{Name: "lookup", InputSchema: jsonschema.MustParse(json.RawMessage(`{"type":"object"}`))}},
			want:   "undefined tool",
		},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			request := &chat.Request{
				Messages:   []chat.Message{chat.NewUserMessage(chat.NewTextPart("hello"))},
				Options:    test.core,
				ToolChoice: test.choice,
				Tools:      test.tools,
			}
			if _, err := model.Call(t.Context(), request); err == nil || !strings.Contains(err.Error(), test.want) {
				t.Fatalf("Call error = %v; want substring %q", err, test.want)
			}
		})
	}

	for _, field := range []map[string]any{
		{"reasoning_effort": "high"},
		{"tool_choice": "auto"},
		{"thinking": map[string]any{"type": "disabled"}},
	} {
		request := &chat.Request{
			Messages: []chat.Message{chat.NewUserMessage(chat.NewTextPart("hello"))},
		}
		if err := request.Options.Extensions.Set(deepseek.RequestExtensionKey, field); err != nil {
			t.Fatal(err)
		}
		if _, err := model.Call(t.Context(), request); err == nil || !errors.Is(err, jsonv2.ErrUnknownName) {
			t.Fatalf("core-owned extension %v error = %v", field, err)
		}
	}
}

func findAssistantMessage(t *testing.T, messages []map[string]any) map[string]any {
	t.Helper()
	for _, message := range messages {
		if message["role"] == "assistant" {
			return message
		}
	}
	t.Fatal("assistant message not found")
	return nil
}
