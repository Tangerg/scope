package mistral

import (
	"testing"

	corechat "github.com/Tangerg/scope/core/chat"
)

func TestChatConfigRefusesDefaultsNoRequestCouldSend(t *testing.T) {
	config := ChatConfig{APIKey: "test", DefaultOptions: corechat.Options{Temperature: new(1.6)}}
	if err := config.Validate(); err == nil {
		t.Error("Validate accepted a temperature that Mistral does not take")
	}
}
