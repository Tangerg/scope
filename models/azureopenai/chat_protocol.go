package azureopenai

import (
	"context"
	"fmt"

	corechat "github.com/Tangerg/scope/core/chat"
	"github.com/Tangerg/scope/models/protocol/openai"
)

// Namespacing preserves provider-specific data without promoting it into the
// shared Core protocol or colliding with another provider.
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
		// Azure documents that reasoning models "will only work with the
		// max_completion_tokens parameter when using the Chat Completions
		// API", and lists max_tokens among the parameters those models do
		// not support. This adapter targets the current v1 endpoint with no
		// dated api-version, which is the surface where the replacement is
		// the documented field — so max_tokens was the one field a caller's
		// MaxOutputTokens could not survive on a GPT-5 or o-series
		// deployment. models/openai speaks the same protocol and already
		// sends the replacement.
		TokenLimitField:    openai.TokenLimitMaxCompletionTokens,
		RequestStreamUsage: true,
	})
	if err != nil {
		return nil, fmt.Errorf("azureopenai: construct chat: %w", err)
	}
	return protocol, nil
}
