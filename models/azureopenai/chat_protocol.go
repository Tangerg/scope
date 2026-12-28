package azureopenai

import (
	"context"
	"fmt"

	"github.com/Tangerg/scope/core/chat"
	openaiprotocol "github.com/Tangerg/scope/models/protocol/openai"
)

const (
	OpenAIRequestExtensionKey     = Provider + openaiprotocol.CompatibleRequestExtensionSuffix
	OpenAIStreamChunkExtensionKey = Provider + openaiprotocol.CompatibleStreamExtensionSuffix
)

type ChatCompletionsConfig struct {
	Config
	DefaultOptions chat.Options
	MaxRetries     *int
}

func (c ChatCompletionsConfig) protocol() (openaiprotocol.ChatModelConfig, error) {
	endpoint, err := c.resolve()
	if err != nil {
		return openaiprotocol.ChatModelConfig{}, err
	}
	return openaiprotocol.ChatModelConfig{
		APIKey: endpoint.apiKey, BaseURL: endpoint.baseURL, HTTPClient: endpoint.httpClient,
		DefaultOptions: c.DefaultOptions, MaxRetries: c.MaxRetries,
	}, nil
}

func (c ChatCompletionsConfig) Validate() error {
	config, err := c.protocol()
	if err != nil {
		return err
	}
	return config.Validate()
}

func NewChatCompletions(ctx context.Context, config ChatCompletionsConfig) (*openaiprotocol.ChatCompletions, error) {
	binding, err := config.protocol()
	if err != nil {
		return nil, err
	}
	protocol, err := openaiprotocol.NewChatCompletions(ctx, binding, openaiprotocol.DialectConfig{
		Provider: Provider,
		// Azure's reasoning models refuse max_tokens.
		TokenLimitField:    openaiprotocol.TokenLimitMaxCompletionTokens,
		RequestStreamUsage: true,
	})
	if err != nil {
		return nil, fmt.Errorf("azureopenai: construct chat: %w", err)
	}
	return protocol, nil
}
