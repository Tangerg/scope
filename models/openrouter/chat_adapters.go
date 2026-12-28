package openrouter

import (
	"cmp"
	"context"
	"encoding/json"
	jsonv2 "encoding/json/v2"
	"errors"
	"fmt"
	"net/http"

	"github.com/Tangerg/scope/core/chat"
	"github.com/Tangerg/scope/core/metadata"
	anthropicprotocol "github.com/Tangerg/scope/models/protocol/anthropic"
	openaiprotocol "github.com/Tangerg/scope/models/protocol/openai"
)

const (
	OpenAIRequestExtensionKey        = Provider + openaiprotocol.CompatibleRequestExtensionSuffix
	OpenAIStreamChunkExtensionKey    = Provider + openaiprotocol.CompatibleStreamExtensionSuffix
	AnthropicRequestExtensionKey     = Provider + anthropicprotocol.CompatibleRequestExtensionSuffix
	AnthropicStreamEventExtensionKey = Provider + anthropicprotocol.CompatibleStreamExtensionSuffix
)

const (
	reasoningField          = "reasoning"
	reasoningDetailsField   = "reasoning_details"
	reasoningEffortField    = "effort"
	reasoningEnabledField   = "enabled"
	reasoningMaxTokensField = "max_tokens"
)

type ChatCompletionsConfig struct {
	APIKey         string
	DefaultOptions chat.Options
	BaseURL        string
	AppURL         string
	AppTitle       string
	HTTPClient     *http.Client
	MaxRetries     *int
}

func (c ChatCompletionsConfig) Validate() error {
	if err := c.protocol().Validate(); err != nil {
		return fmt.Errorf("openrouter: %w", err)
	}
	return nil
}

func (c ChatCompletionsConfig) protocol() openaiprotocol.ChatModelConfig {
	return openaiprotocol.ChatModelConfig{
		APIKey: c.APIKey, DefaultOptions: c.DefaultOptions,
		BaseURL: cmp.Or(c.BaseURL, BaseURL), HTTPClient: c.HTTPClient, MaxRetries: c.MaxRetries,
		Headers: providerHeaders(c.AppURL, c.AppTitle),
	}
}

func NewChatCompletions(ctx context.Context, config ChatCompletionsConfig) (*chat.StreamModel, error) {
	if err := config.Validate(); err != nil {
		return nil, err
	}
	dialect := openaiprotocol.DialectConfig{
		Provider:        Provider,
		PrepareRequest:  prepareOpenAIRequest,
		TokenLimitField: openaiprotocol.TokenLimitMaxCompletionTokens,
		SupportsTopK:    true,
		Reasoning: openaiprotocol.ReasoningDetailsConfig{
			TextField:       openaiprotocol.TextReasoning,
			DetailsField:    reasoningDetailsField,
			ReplayPlainText: true,
		},
	}
	protocol, err := openaiprotocol.NewChatCompletions(ctx, config.protocol(), dialect)
	if err != nil {
		return nil, fmt.Errorf("openrouter: construct OpenAI-compatible chat: %w", err)
	}
	return chat.NewStreamModel(protocol)
}

type MessagesConfig struct {
	APIKey         string
	DefaultOptions chat.Options
	BaseURL        string
	AppURL         string
	AppTitle       string
	HTTPClient     *http.Client
	MaxRetries     *int
}

func (m MessagesConfig) Validate() error {
	if err := m.protocol().Validate(); err != nil {
		return fmt.Errorf("openrouter: %w", err)
	}
	return nil
}

func (m MessagesConfig) protocol() anthropicprotocol.MessagesConfig {
	return anthropicprotocol.MessagesConfig{
		APIKey: m.APIKey, DefaultOptions: m.DefaultOptions,
		BaseURL: cmp.Or(m.BaseURL, BaseURLAnthropic), HTTPClient: m.HTTPClient, MaxRetries: m.MaxRetries,
		Headers: providerHeaders(m.AppURL, m.AppTitle),
	}
}

func NewMessages(ctx context.Context, config MessagesConfig) (*chat.StreamModel, error) {
	if err := config.Validate(); err != nil {
		return nil, err
	}
	protocol, err := anthropicprotocol.NewMessages(ctx, config.protocol(), anthropicprotocol.Dialect{
		Provider:         Provider,
		Revision:         anthropicprotocol.MessagesRevision20230601,
		APIKeyScheme:     anthropicprotocol.APIKeySchemeBearer,
		SupportsSampling: true,
	})
	if err != nil {
		return nil, fmt.Errorf("openrouter: construct Anthropic-compatible chat: %w", err)
	}
	return chat.NewStreamModel(protocol)
}

func providerHeaders(appURL, appTitle string) http.Header {
	headers := make(http.Header)
	if appURL != "" {
		headers.Set(HeaderReferer, appURL)
	}
	if appTitle != "" {
		headers.Set(HeaderAppTitle, appTitle)
	}
	return headers
}

func prepareOpenAIRequest(source *chat.Request, _ *openaiprotocol.CompatibleRequest) error {
	fields, _, err := source.Options.Extensions.Decode[map[string]json.RawMessage](OpenAIRequestExtensionKey)
	if err != nil {
		return err
	}
	if raw, found := fields[reasoningField]; found {
		var reasoning map[string]json.RawMessage
		if err := jsonv2.Unmarshal(raw, &reasoning); err != nil {
			return fmt.Errorf("openrouter: reasoning: %w", err)
		}
		if _, found := reasoning[reasoningEffortField]; found {
			return fmt.Errorf("openrouter: reasoning.effort belongs to options.reasoning_effort: %w", metadata.ErrCoreOwnedField)
		}
		if _, found := reasoning[reasoningEnabledField]; found {
			return fmt.Errorf("openrouter: reasoning.enabled belongs to options.reasoning_effort: %w", metadata.ErrCoreOwnedField)
		}
		if _, found := reasoning[reasoningMaxTokensField]; found && source.Options.ReasoningEffort != "" {
			return errors.New("openrouter: reasoning.max_tokens cannot be combined with options.reasoning_effort")
		}
	}
	return nil
}
