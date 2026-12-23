package azureopenai

import (
	"context"
	"fmt"

	corechat "github.com/Tangerg/scope/core/chat"
	"github.com/Tangerg/scope/models/protocol/openai"
)

const (
	OpenAIRequestExtensionKey     = Provider + openai.CompatibleRequestExtensionSuffix
	OpenAIStreamChunkExtensionKey = Provider + openai.CompatibleStreamExtensionSuffix
)

type ChatCompletionsConfig struct {
	Config
	DefaultOptions corechat.Options
	MaxRetries     *int
}

func (c ChatCompletionsConfig) protocol() (openai.ChatModelConfig, error) {
	endpoint, err := c.resolve()
	if err != nil {
		return openai.ChatModelConfig{}, err
	}
	return openai.ChatModelConfig{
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

func NewChatCompletions(ctx context.Context, config ChatCompletionsConfig) (*openai.ChatCompletions, error) {
	binding, err := config.protocol()
	if err != nil {
		return nil, err
	}
	protocol, err := openai.NewChatCompletions(ctx, binding, openai.DialectConfig{
		Provider: Provider,
		// Azure's reasoning models refuse max_tokens.
		TokenLimitField:    openai.TokenLimitMaxCompletionTokens,
		RequestStreamUsage: true,
	})
	if err != nil {
		return nil, fmt.Errorf("azureopenai: construct chat: %w", err)
	}
	return protocol, nil
}
