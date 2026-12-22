package azureopenai_test

import (
	"testing"

	"github.com/Tangerg/scope/core/chat"
	"github.com/Tangerg/scope/models/azureopenai"
	"github.com/Tangerg/scope/models/protocol/openai/openaitest"
)

func TestChatCompletionsReportUsage(t *testing.T) {
	openaitest.RunUsageContract(t, func(baseURL string) (chat.Model, error) {
		return azureopenai.NewChatCompletions(t.Context(), azureopenai.ChatCompletionsConfig{
			Config:         azureopenai.Config{APIKey: "test", BaseURL: baseURL + "/openai/v1/"},
			DefaultOptions: chat.Options{Model: "model"},
		})
	})
}
