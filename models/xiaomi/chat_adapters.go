package xiaomi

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
	OpenAIRequestExtensionKey        = Provider + openaiprotocol.CompatibleRequestExtensionSuffix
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
		return fmt.Errorf("xiaomi: %w", err)
	}
	_, err := decodeExtensions(c.DefaultOptions.Extensions, OpenAIRequestExtensionKey)
	return err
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
		PrepareRequest:  prepareOpenAIRequest,
		TokenLimitField: openaiprotocol.TokenLimitMaxCompletionTokens,
		Reasoning:       openaiprotocol.TextReasoningConfig{Fields: []openaiprotocol.TextReasoningField{openaiprotocol.TextReasoningContent}, Replay: openaiprotocol.TextReasoningReplayWithToolCalls},
	}
	protocol, err := openaiprotocol.NewChatCompletions(ctx, config.protocol(), dialect)
	if err != nil {
		return nil, fmt.Errorf("xiaomi: construct OpenAI-compatible chat: %w", err)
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
		return fmt.Errorf("xiaomi: %w", err)
	}
	_, err := decodeExtensions(m.DefaultOptions.Extensions, AnthropicRequestExtensionKey)
	return err
}

func (m MessagesConfig) protocol() anthropicprotocol.MessagesConfig {
	return anthropicprotocol.MessagesConfig{APIKey: m.APIKey, DefaultOptions: m.DefaultOptions, BaseURL: cmp.Or(m.BaseURL, BaseURLAnthropic), HTTPClient: m.HTTPClient, MaxRetries: m.MaxRetries}
}

func NewMessages(ctx context.Context, config MessagesConfig) (*chat.StreamModel, error) {
	if err := config.Validate(); err != nil {
		return nil, err
	}
	protocol, err := anthropicprotocol.NewMessages(ctx, config.protocol(), anthropicprotocol.Dialect{
		Provider:         Provider,
		Revision:         anthropicprotocol.MessagesRevision20230601,
		APIKeyScheme:     anthropicprotocol.APIKeySchemeAPIKey,
		SupportsSampling: true,
		PrepareRequest:   prepareAnthropicRequest,
	})
	if err != nil {
		return nil, fmt.Errorf("xiaomi: construct Anthropic-compatible chat: %w", err)
	}
	return chat.NewStreamModel(protocol)
}
