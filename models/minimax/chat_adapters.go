package minimax

import (
	"cmp"
	"context"
	"fmt"
	"net/http"

	"github.com/Tangerg/scope/core/chat"
	anthropicprotocol "github.com/Tangerg/scope/models/protocol/anthropic"
	openaiprotocol "github.com/Tangerg/scope/models/protocol/openai"
)

const (
	OpenAIStreamChunkExtensionKey    = Provider + openaiprotocol.CompatibleStreamExtensionSuffix
	AnthropicRequestExtensionKey     = Provider + anthropicprotocol.CompatibleRequestExtensionSuffix
	AnthropicStreamEventExtensionKey = Provider + anthropicprotocol.CompatibleStreamExtensionSuffix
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
		return fmt.Errorf("minimax: %w", err)
	}
	if _, _, err := c.DefaultOptions.Extensions.Decode[ChatRequestOptions](RequestExtensionKey); err != nil {
		return fmt.Errorf("minimax: DefaultOptions: %w", err)
	}
	return nil
}

func (c ChatCompletionsConfig) protocol() openaiprotocol.ChatModelConfig {
	return openaiprotocol.ChatModelConfig{APIKey: c.APIKey, DefaultOptions: c.DefaultOptions, BaseURL: cmp.Or(c.BaseURL, BaseURLIntl), HTTPClient: c.HTTPClient, MaxRetries: c.MaxRetries}
}

func NewChatCompletions(ctx context.Context, config ChatCompletionsConfig) (*chat.StreamModel, error) {
	if err := config.Validate(); err != nil {
		return nil, err
	}
	dialect := openaiprotocol.DialectConfig{
		Provider:                   Provider,
		TokenLimitField:            openaiprotocol.TokenLimitMaxCompletionTokens,
		Reasoning:                  openaiprotocol.TextReasoningConfig{Fields: []openaiprotocol.TextReasoningField{openaiprotocol.TextReasoningContent}, Replay: openaiprotocol.TextReasoningReplayAlways},
		PrepareRequest:             prepareOpenAIRequest,
		RequestStreamUsage:         true,
		DisableRawRequestExtension: true,
		IgnoredOptions:             []openaiprotocol.ChatOption{openaiprotocol.ChatOptionPresencePenalty, openaiprotocol.ChatOptionFrequencyPenalty},
	}
	protocol, err := openaiprotocol.NewChatCompletions(ctx,
		config.protocol(),
		dialect,
	)
	if err != nil {
		return nil, fmt.Errorf("minimax: construct OpenAI-compatible chat: %w", err)
	}
	return chat.NewStreamModel(protocol)
}

type MessagesConfig struct {
	APIKey         string
	DefaultOptions chat.Options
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

func (m MessagesConfig) protocol() anthropicprotocol.MessagesConfig {
	return anthropicprotocol.MessagesConfig{APIKey: m.APIKey, DefaultOptions: m.DefaultOptions, BaseURL: cmp.Or(m.BaseURL, BaseURLIntlAnthropic), HTTPClient: m.HTTPClient, MaxRetries: m.MaxRetries}
}

func NewMessages(ctx context.Context, config MessagesConfig) (*chat.StreamModel, error) {
	if err := config.Validate(); err != nil {
		return nil, err
	}
	protocol, err := anthropicprotocol.NewMessages(ctx, config.protocol(), anthropicprotocol.Dialect{
		Provider:         Provider,
		Revision:         anthropicprotocol.MessagesRevision20230601,
		APIKeyScheme:     anthropicprotocol.APIKeySchemeXAPIKey,
		SupportsSampling: true,
		PrepareRequest:   prepareAnthropicRequest,
	})
	if err != nil {
		return nil, fmt.Errorf("minimax: construct Anthropic-compatible chat: %w", err)
	}
	return chat.NewStreamModel(protocol)
}
