package minimax_test

import (
	"testing"

	"github.com/Tangerg/scope/models/minimax"
)

func TestAnthropicChatConstructorValidatesCredential(t *testing.T) {
	if _, err := minimax.NewMessages(t.Context(), minimax.MessagesConfig{}); err == nil {
		t.Fatal("NewMessages(t.Context(), ) accepted an absent credential")
	}
	model, err := minimax.NewMessages(t.Context(), minimax.MessagesConfig{APIKey: "test-key"})
	if err != nil {
		t.Fatal(err)
	}
	if model == nil {
		t.Fatal("NewMessages(t.Context(), ) = nil")
	}
}
