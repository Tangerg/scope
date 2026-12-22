package groq_test

import (
	"testing"

	"github.com/Tangerg/scope/core/chat"
	"github.com/Tangerg/scope/models/groq"
	"github.com/Tangerg/scope/models/protocol/openai/openaitest"
)

func TestChatCompletionsReportUsage(t *testing.T) {
	openaitest.RunUsageContract(t, func(baseURL string) (chat.Model, error) {
		return groq.NewChatCompletions(t.Context(), groq.ChatCompletionsConfig{APIKey: "test", BaseURL: baseURL, DefaultOptions: chat.Options{Model: "model"}})
	})
}
