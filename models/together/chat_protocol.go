package together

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
		return fmt.Errorf("together: %w", err)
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
	dialect := openaiprotocol.DialectConfig{
		Provider:        Provider,
		TokenLimitField: openaiprotocol.TokenLimitMaxTokens,
		SupportsTopK:    true,
		Reasoning:       openaiprotocol.TextReasoningConfig{Fields: []openaiprotocol.TextReasoningField{openaiprotocol.TextReasoning, openaiprotocol.TextReasoningContent}, Replay: openaiprotocol.TextReasoningReplayAlways},
	}
	protocol, err := openaiprotocol.NewChatCompletions(ctx,
		config.protocol(),
		dialect,
	)
	if err != nil {
		return nil, fmt.Errorf("together: construct OpenAI-compatible chat: %w", err)
	}
	return chat.NewStreamModel(protocol)
}
