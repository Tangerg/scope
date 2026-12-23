package groq

import (
	"cmp"
	"context"
	"fmt"
	"net/http"

	corechat "github.com/Tangerg/scope/core/chat"
	"github.com/Tangerg/scope/models/protocol/openai"
)

const (
	OpenAIRequestExtensionKey     = Provider + openai.CompatibleRequestExtensionSuffix
	OpenAIStreamChunkExtensionKey = Provider + openai.CompatibleStreamExtensionSuffix
)

type ChatCompletionsConfig struct {
	APIKey         string
	DefaultOptions corechat.Options
	BaseURL        string
	HTTPClient     *http.Client
	MaxRetries     *int
}

func (c ChatCompletionsConfig) Validate() error {
	if err := c.protocol().Validate(); err != nil {
		return fmt.Errorf("groq: %w", err)
	}
	return nil
}

func (c ChatCompletionsConfig) protocol() openai.ChatModelConfig {
	return openai.ChatModelConfig{APIKey: c.APIKey, DefaultOptions: c.DefaultOptions, BaseURL: cmp.Or(c.BaseURL, BaseURL), HTTPClient: c.HTTPClient, MaxRetries: c.MaxRetries}
}

func NewChatCompletions(ctx context.Context, config ChatCompletionsConfig) (*corechat.StreamModel, error) {
	if err := config.Validate(); err != nil {
		return nil, err
	}
	// Groq deprecates max_tokens.
	dialect := openai.DialectConfig{
		Provider:           Provider,
		TokenLimitField:    openai.TokenLimitMaxCompletionTokens,
		RequestStreamUsage: true,
		Reasoning:          openai.TextReasoningConfig{Fields: []openai.TextReasoningField{openai.TextReasoning}, Replay: openai.TextReasoningReplayNever},
		NativeOutputFormat: nativeOutputFormat,
		// Qwen adds none and default, and Muse Spark adds xhigh.
		ReasoningEfforts: []corechat.ReasoningEffort{"none", "default", "low", "medium", "high", "xhigh"},
	}
	protocol, err := openai.NewChatCompletions(ctx, config.protocol(), dialect)
	if err != nil {
		return nil, fmt.Errorf("groq: construct OpenAI-compatible chat: %w", err)
	}
	return corechat.NewStreamModel(protocol)
}

// Groq does not stream json_schema.
func nativeOutputFormat(format corechat.OutputFormatType) bool {
	return format != corechat.OutputFormatJSONSchema
}
