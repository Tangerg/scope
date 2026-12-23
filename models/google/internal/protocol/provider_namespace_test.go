package protocol

import (
	"testing"

	"github.com/Tangerg/scope/core/embedding"
)

func TestBindingsRejectAProviderThatCannotNameExtensionKeys(t *testing.T) {
	client := ClientConfig{APIKey: "key"}
	if err := (ChatConfig{Provider: "my provider", Client: client}).Validate(); err == nil {
		t.Error("chat binding accepted the provider")
	}
	if err := (EmbeddingModelConfig{Provider: "my provider", Client: client, DefaultOptions: embedding.Options{Model: "m"}}).Validate(); err == nil {
		t.Error("embedding binding accepted the provider")
	}
	if err := (EmbeddingModelConfig{Provider: "google", Client: client}).Validate(); err != nil {
		t.Errorf("embedding binding refused defaults without a model: %v", err)
	}
}
