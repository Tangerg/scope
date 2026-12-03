package moonshot_test

import (
	jsonv2 "encoding/json/v2"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"

	corechat "github.com/Tangerg/scope/core/chat"
	"github.com/Tangerg/scope/models/moonshot"
	"github.com/Tangerg/scope/models/protocol/openai"
)

func TestAnthropicChatConstructorValidatesCredential(t *testing.T) {
	if _, err := moonshot.NewMessages(t.Context(), moonshot.MessagesConfig{}); err == nil {
		t.Fatal("NewMessages(t.Context(), ) accepted an absent credential")
	}
	model, err := moonshot.NewMessages(t.Context(), moonshot.MessagesConfig{APIKey: "test-key"})
	if err != nil {
		t.Fatal(err)
	}
	if model == nil {
		t.Fatal("NewMessages(t.Context(), ) = nil")
	}
}

func TestChatUsesCurrentKimiWireContract(t *testing.T) {
	var body map[string]any
	server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		if err := jsonv2.UnmarshalRead(request.Body, &body); err != nil {
			t.Errorf("decode request: %v", err)
			http.Error(writer, "invalid request", http.StatusBadRequest)
			return
		}
		writer.Header().Set("Content-Type", "text/event-stream")
		fmt.Fprintf(writer, "data: %s\n\ndata: [DONE]\n\n", `{"id":"chat-1","model":"kimi-k3","choices":[{"index":0,"finish_reason":"stop","delta":{"role":"assistant","content":"answer","reasoning_content":"thinking"}}],"object":"chat.completion.chunk"}`)
	}))
	t.Cleanup(server.Close)

	maxTokens := int64(4096)
	model, err := moonshot.NewChatCompletions(t.Context(), moonshot.ChatCompletionsConfig{
		APIKey:  "test-key",
		BaseURL: server.URL,
		DefaultOptions: corechat.Options{
			Model:           moonshot.ModelK3,
			MaxOutputTokens: &maxTokens,
		},
	})
	if err != nil {
		t.Fatalf("NewChatCompletions: %v", err)
	}
	previousThinking, err := openai.NewTextReasoningPart("moonshot", openai.TextReasoningContent, "previous thinking")
	if err != nil {
		t.Fatalf("NewTextReasoningPart: %v", err)
	}
	request := &corechat.Request{Messages: []corechat.Message{
		corechat.NewUserMessage(corechat.NewTextPart("continue")),
		corechat.NewAssistantMessage(previousThinking, corechat.NewTextPart("previous answer")),
		corechat.NewUserMessage(corechat.NewTextPart("again")),
	}}
	request.Options.ReasoningEffort = "high"
	response, err := model.Call(t.Context(), request)
	if err != nil {
		t.Fatalf("Call: %v", err)
	}
	if body["max_completion_tokens"] != float64(maxTokens) {
		t.Fatalf("max_completion_tokens = %#v", body["max_completion_tokens"])
	}
	if _, found := body["max_tokens"]; found {
		t.Fatalf("deprecated max_tokens sent: %#v", body)
	}
	if body["reasoning_effort"] != "high" {
		t.Fatalf("reasoning_effort = %#v", body["reasoning_effort"])
	}
	messages := body["messages"].([]any)
	if messages[1].(map[string]any)["reasoning_content"] != "previous thinking" {
		t.Fatalf("assistant history = %#v", messages[1])
	}
	parts := response.Output.Message.Parts
	if len(parts) != 2 || parts[0].Kind != corechat.PartReasoning || parts[0].Text != "thinking" || parts[1].Text != "answer" {
		t.Fatalf("response parts = %#v", parts)
	}
}

func TestChatRejectsK2ThinkingOptionsForK3(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, _ *http.Request) {
		t.Error("request must fail before transport")
		http.Error(writer, "unexpected request", http.StatusBadRequest)
	}))
	t.Cleanup(server.Close)
	model, err := moonshot.NewChatCompletions(t.Context(), moonshot.ChatCompletionsConfig{
		APIKey:         "test-key",
		BaseURL:        server.URL,
		DefaultOptions: corechat.Options{Model: moonshot.ModelK3},
	})
	if err != nil {
		t.Fatalf("NewChatCompletions: %v", err)
	}
	request := &corechat.Request{Messages: []corechat.Message{corechat.NewUserMessage(corechat.NewTextPart("hello"))}}
	if err := request.Options.Extensions.Set(moonshot.RequestExtensionKey, moonshot.ChatRequestOptions{
		Thinking: &moonshot.Thinking{Type: moonshot.ThinkingEnabled, Keep: moonshot.ThinkingKeepAll},
	}); err != nil {
		t.Fatalf("SetExtension: %v", err)
	}
	if _, err := model.Call(t.Context(), request); err == nil {
		t.Fatal("Call succeeded; want model-specific validation error")
	}
}

func TestThinkingRulesFollowEachKimiModel(t *testing.T) {
	user := corechat.NewUserMessage(corechat.NewTextPart("hello"))
	for _, test := range []struct {
		name     string
		model    string
		thinking moonshot.Thinking
		effort   corechat.ReasoningEffort
		valid    bool
	}{
		{name: "code preserves thinking without keep", model: "kimi-k2.7-code", thinking: moonshot.Thinking{Type: moonshot.ThinkingEnabled}, valid: true},
		{name: "K3.1 Pro refuses a thinking toggle", model: moonshot.ModelK31Pro, thinking: moonshot.Thinking{Type: moonshot.ThinkingDisabled}},
		{name: "K3.1 Pro highspeed refuses a thinking toggle", model: moonshot.ModelK31ProHighSpeed, thinking: moonshot.Thinking{Type: moonshot.ThinkingDisabled}},
		{name: "code refuses disabled thinking", model: "kimi-k2.7-code", thinking: moonshot.Thinking{Type: moonshot.ThinkingDisabled}},
		{name: "K2.6 may disable thinking", model: "kimi-k2.6", thinking: moonshot.Thinking{Type: moonshot.ThinkingDisabled}, valid: true},
		{name: "K2.6 refuses reasoning effort", model: "kimi-k2.6", thinking: moonshot.Thinking{Type: moonshot.ThinkingEnabled}, effort: "high"},
	} {
		t.Run(test.name, func(t *testing.T) {
			request := &corechat.Request{Messages: []corechat.Message{user}, Options: corechat.Options{Model: test.model, ReasoningEffort: test.effort}}
			err := moonshot.ChatRequestOptions{Thinking: &test.thinking}.ValidateFor(request)
			if (err == nil) != test.valid {
				t.Fatalf("ValidateFor = %v, want valid %t", err, test.valid)
			}
		})
	}
}
