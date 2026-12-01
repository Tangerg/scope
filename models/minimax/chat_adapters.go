package minimax

import (
	"cmp"
	"context"
	"fmt"
	"net/http"

	corechat "github.com/Tangerg/scope/core/chat"
	"github.com/Tangerg/scope/models/protocol/anthropic"
	"github.com/Tangerg/scope/models/protocol/openai"
)

// Namespacing preserves provider-specific data without promoting it into the
// shared Core protocol or colliding with another provider.
const (
	reasoningDetailsField = "reasoning_details"

	OpenAIStreamChunkExtensionKey    = Provider + openai.CompatibleStreamExtensionSuffix
	AnthropicRequestExtensionKey     = Provider + anthropic.CompatibleRequestExtensionSuffix
	AnthropicStreamEventExtensionKey = Provider + anthropic.CompatibleStreamExtensionSuffix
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
		return fmt.Errorf("minimax: %w", err)
	}
	if _, _, err := c.DefaultOptions.Extensions.Decode[ChatRequestOptions](RequestExtensionKey); err != nil {
		return fmt.Errorf("minimax: DefaultOptions: %w", err)
	}
	return nil
}

func (c ChatCompletionsConfig) protocol() openai.ChatModelConfig {
	return openai.ChatModelConfig{APIKey: c.APIKey, DefaultOptions: c.DefaultOptions, BaseURL: cmp.Or(c.BaseURL, BaseURLIntl), HTTPClient: c.HTTPClient, MaxRetries: c.MaxRetries}
}

func NewChatCompletions(ctx context.Context, config ChatCompletionsConfig) (*corechat.StreamModel, error) {
	if err := config.Validate(); err != nil {
		return nil, err
	}
	dialect := openai.DialectConfig{
		Provider:        Provider,
		TokenLimitField: openai.TokenLimitMaxCompletionTokens,
		Reasoning: openai.ReasoningDetailsConfig{
			TextField:       openai.TextReasoningContent,
			DetailsField:    reasoningDetailsField,
			ReplayPlainText: true,
		},
		PrepareRequest:             prepareOpenAIRequest,
		DisableRawRequestExtension: true,
		IgnoredOptions: []openai.ChatOption{
			openai.ChatOptionTemperature, openai.ChatOptionTopP,
			openai.ChatOptionPresencePenalty, openai.ChatOptionFrequencyPenalty,
		},
	}
	protocol, err := openai.NewChatCompletions(ctx,
		config.protocol(),
		dialect,
	)
	if err != nil {
		return nil, fmt.Errorf("minimax: construct OpenAI-compatible chat: %w", err)
	}
	return corechat.NewStreamModel(protocol)
}

type MessagesConfig struct {
	APIKey         string
	DefaultOptions corechat.Options
	BaseURL        string
	HTTPClient     *http.Client
	MaxRetries     *int
}

func (m MessagesConfig) Validate() error {
	if err := m.protocol().Validate(); err != nil {
		return fmt.Errorf("minimax: %w", err)
	}
	return nil
}

func (m MessagesConfig) protocol() anthropic.MessagesConfig {
	return anthropic.MessagesConfig{APIKey: m.APIKey, DefaultOptions: m.DefaultOptions, BaseURL: cmp.Or(m.BaseURL, BaseURLIntlAnthropic), HTTPClient: m.HTTPClient, MaxRetries: m.MaxRetries}
}

func NewMessages(ctx context.Context, config MessagesConfig) (*corechat.StreamModel, error) {
	if err := config.Validate(); err != nil {
		return nil, err
	}
	protocol, err := anthropic.NewMessages(ctx, config.protocol(), anthropic.Dialect{Provider: Provider, Revision: anthropic.MessagesRevision20230601, APIKeyScheme: anthropic.APIKeySchemeXAPIKey, PrepareRequest: prepareAnthropicRequest})
	if err != nil {
		return nil, fmt.Errorf("minimax: construct Anthropic-compatible chat: %w", err)
	}
	return corechat.NewStreamModel(protocol)
}
