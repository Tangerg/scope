package google_test

import (
	"testing"

	"github.com/Tangerg/scope/core/chat"
	"github.com/Tangerg/scope/models/google"
	"github.com/Tangerg/scope/models/protocol/openai/openaitest"
)

func TestChatCompletionsReportUsage(t *testing.T) {
	openaitest.RunUsageContract(t, func(baseURL string) (chat.Model, error) {
		return google.NewChatCompletions(t.Context(), google.ChatCompletionsConfig{APIKey: "test", BaseURL: baseURL, DefaultOptions: chat.Options{Model: "model"}})
	})
}
