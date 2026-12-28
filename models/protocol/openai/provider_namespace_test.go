package openai_test

import (
	"testing"

	"github.com/Tangerg/scope/core/embedding"
	openaiprotocol "github.com/Tangerg/scope/models/protocol/openai"
)

func TestBindingsRejectAProviderThatCannotNameExtensionKeys(t *testing.T) {
	const provider = "my provider"
	if err := (openaiprotocol.ResponsesDialect{Provider: provider}).Validate(); err == nil {
		t.Error("Responses dialect accepted the provider")
	}
	if _, err := openaiprotocol.NewChatCompletions(t.Context(), openaiprotocol.ChatModelConfig{APIKey: "key", BaseURL: "https://api.example"}, openaiprotocol.DialectConfig{Provider: provider}); err == nil {
		t.Error("Chat Completions accepted the provider")
	}
	if err := (openaiprotocol.EmbeddingModelConfig{Provider: provider, APIKey: "key", BaseURL: "https://api.example", DefaultOptions: embedding.Options{Model: "m"}}).Validate(); err == nil {
		t.Error("embedding binding accepted the provider")
	}
}
