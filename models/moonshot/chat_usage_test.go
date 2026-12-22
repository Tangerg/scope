package moonshot_test

import (
	"testing"

	"github.com/Tangerg/scope/core/chat"
	"github.com/Tangerg/scope/models/moonshot"
	"github.com/Tangerg/scope/models/protocol/openai/openaitest"
)

func TestChatCompletionsReportUsage(t *testing.T) {
	openaitest.RunUsageContract(t, func(baseURL string) (chat.Model, error) {
		return moonshot.NewChatCompletions(t.Context(), moonshot.ChatCompletionsConfig{APIKey: "test", BaseURL: baseURL, DefaultOptions: chat.Options{Model: "model"}})
	})
}
