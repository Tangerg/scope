package groq

import (
	"cmp"
	"context"
	"fmt"
	"net/http"

	"github.com/Tangerg/scope/core/chat"
	openaiprotocol "github.com/Tangerg/scope/models/protocol/openai"
)

const (
	OpenAIRequestExtensionKey     = Provider + openaiprotocol.CompatibleRequestExtensionSuffix
	OpenAIStreamChunkExtensionKey = Provider + openaiprotocol.CompatibleStreamExtensionSuffix
)

type ChatCompletionsConfig struct {
	APIKey         string
	DefaultOptions chat.Options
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

func (c ChatCompletionsConfig) protocol() openaiprotocol.ChatModelConfig {
	return openaiprotocol.ChatModelConfig{APIKey: c.APIKey, DefaultOptions: c.DefaultOptions, BaseURL: cmp.Or(c.BaseURL, BaseURL), HTTPClient: c.HTTPClient, MaxRetries: c.MaxRetries}
}

func NewChatCompletions(ctx context.Context, config ChatCompletionsConfig) (*chat.StreamModel, error) {
	if err := config.Validate(); err != nil {
		return nil, err
	}
	// Groq deprecates max_tokens.
	dialect := openaiprotocol.DialectConfig{
		Provider:           Provider,
		TokenLimitField:    openaiprotocol.TokenLimitMaxCompletionTokens,
		RequestStreamUsage: true,
		Reasoning:          openaiprotocol.TextReasoningConfig{Fields: []openaiprotocol.TextReasoningField{openaiprotocol.TextReasoning}, Replay: openaiprotocol.TextReasoningReplayNever},
		NativeOutputFormat: nativeOutputFormat,
	}
	protocol, err := openaiprotocol.NewChatCompletions(ctx, config.protocol(), dialect)
	if err != nil {
		return nil, fmt.Errorf("groq: construct OpenAI-compatible chat: %w", err)
	}
	return chat.NewStreamModel(protocol)
}

// Groq does not stream json_schema.
func nativeOutputFormat(format chat.OutputFormatType) bool {
	return format != chat.OutputFormatJSONSchema
}
