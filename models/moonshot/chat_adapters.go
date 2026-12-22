package moonshot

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
		return fmt.Errorf("moonshot: %w", err)
	}
	if _, _, err := c.DefaultOptions.Extensions.Decode[ChatRequestOptions](RequestExtensionKey); err != nil {
		return fmt.Errorf("moonshot: DefaultOptions: %w", err)
	}
	return nil
}

func (c ChatCompletionsConfig) protocol() openai.ChatModelConfig {
	return openai.ChatModelConfig{APIKey: c.APIKey, DefaultOptions: c.DefaultOptions, BaseURL: cmp.Or(c.BaseURL, BaseURL), HTTPClient: c.HTTPClient, MaxRetries: c.MaxRetries}
}

// maximumTemperature is the top of the range Moonshot documents for its
// OpenAI-compatible endpoint: "Kimi API 的 temperature 参数的取值范围是
// [0, 1]，而 OpenAI 的 temperature 参数的取值范围是 [0, 2]". Refusing above it
// beats sending a value the provider documents as out of range.
const maximumTemperature = 1.0

func NewChatCompletions(ctx context.Context, config ChatCompletionsConfig) (*corechat.StreamModel, error) {
	if err := config.Validate(); err != nil {
		return nil, err
	}
	dialect := openai.DialectConfig{
		Provider:                   Provider,
		PrepareRequest:             prepareOpenAIRequest,
		TokenLimitField:            openai.TokenLimitMaxCompletionTokens,
		RequestStreamUsage:         true,
		DisableRawRequestExtension: true,
		MaxTemperature:             new(float64(maximumTemperature)),
		Reasoning:                  openai.TextReasoningConfig{Fields: []openai.TextReasoningField{openai.TextReasoningContent}, Replay: openai.TextReasoningReplayAlways},
	}
	protocol, err := openai.NewChatCompletions(ctx, config.protocol(), dialect)
	if err != nil {
		return nil, fmt.Errorf("moonshot: construct OpenAI-compatible chat: %w", err)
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
		return fmt.Errorf("moonshot: %w", err)
	}
	return nil
}

func (m MessagesConfig) protocol() anthropic.MessagesConfig {
	return anthropic.MessagesConfig{APIKey: m.APIKey, DefaultOptions: m.DefaultOptions, BaseURL: cmp.Or(m.BaseURL, BaseURLAnthropic), HTTPClient: m.HTTPClient, MaxRetries: m.MaxRetries}
}

func NewMessages(ctx context.Context, config MessagesConfig) (*corechat.StreamModel, error) {
	if err := config.Validate(); err != nil {
		return nil, err
	}
	protocol, err := anthropic.NewMessages(ctx, config.protocol(), anthropic.Dialect{Provider: Provider, Revision: anthropic.MessagesRevision20230601, APIKeyScheme: anthropic.APIKeySchemeXAPIKey, SupportsSampling: true})
	if err != nil {
		return nil, fmt.Errorf("moonshot: construct Anthropic-compatible chat: %w", err)
	}
	return corechat.NewStreamModel(protocol)
}
