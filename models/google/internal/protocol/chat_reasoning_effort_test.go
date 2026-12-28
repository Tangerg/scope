package protocol

import (
	"errors"
	"testing"

	"github.com/Tangerg/scope/core/chat"
	"github.com/Tangerg/scope/core/metadata"
)

func TestProtocolRequestMapsCoreReasoningEffort(t *testing.T) {
	request := validReasoningRequest(t, "max")
	if err := request.Options.Extensions.Set(RequestExtensionKey, map[string]any{
		"thinkingConfig": map[string]any{"includeThoughts": true},
	}); err != nil {
		t.Fatal(err)
	}
	_, _, config, err := mapProtocolRequest("google", chat.Options{Model: "gemini-3-pro"}, request)
	if err != nil {
		t.Fatal(err)
	}
	if config.ThinkingConfig == nil || config.ThinkingConfig.ThinkingLevel != "MAX" || !config.ThinkingConfig.IncludeThoughts {
		t.Fatalf("thinking config = %#v", config.ThinkingConfig)
	}
}

func TestProtocolRequestRejectsDuplicateReasoningEffort(t *testing.T) {
	request := validReasoningRequest(t, "high")
	if err := request.Options.Extensions.Set(RequestExtensionKey, map[string]any{
		"thinkingConfig": map[string]any{"thinkingLevel": "LOW"},
	}); err != nil {
		t.Fatal(err)
	}
	if _, _, _, err := mapProtocolRequest("google", chat.Options{Model: "gemini-3-pro"}, request); err == nil || !errors.Is(err, metadata.ErrCoreOwnedField) {
		t.Fatalf("duplicate owner error = %v", err)
	}
}

func validReasoningRequest(t *testing.T, effort chat.ReasoningEffort) *chat.Request {
	t.Helper()
	request, err := chat.NewRequest(chat.NewUserMessage(chat.NewTextPart("hello")))
	if err != nil {
		t.Fatal(err)
	}
	request.Options.ReasoningEffort = effort
	return request
}
