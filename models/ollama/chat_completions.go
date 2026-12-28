package ollama

import (
	"cmp"
	"context"
	"fmt"
	"net/http"
	"strings"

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

func (c ChatCompletionsConfig) protocol() openaiprotocol.ChatModelConfig {
	return openaiprotocol.ChatModelConfig{
		APIKey:         cmp.Or(c.APIKey, "ollama"),
		BaseURL:        resolveOpenAIBaseURL(c.BaseURL),
		HTTPClient:     c.HTTPClient,
		DefaultOptions: c.DefaultOptions,
		MaxRetries:     c.MaxRetries,
	}
}

func (c ChatCompletionsConfig) Validate() error {
	if err := c.protocol().Validate(); err != nil {
		return fmt.Errorf("ollama: %w", err)
	}
	return nil
}

func NewChatCompletions(ctx context.Context, config ChatCompletionsConfig) (*chat.StreamModel, error) {
	if err := config.Validate(); err != nil {
		return nil, err
	}
	protocol, err := openaiprotocol.NewChatCompletions(ctx, config.protocol(), openaiprotocol.DialectConfig{Provider: Provider, TokenLimitField: openaiprotocol.TokenLimitMaxTokens, RequestStreamUsage: true})
	if err != nil {
		return nil, fmt.Errorf("ollama: construct OpenAI-compatible chat: %w", err)
	}
	return chat.NewStreamModel(protocol)
}

func resolveOpenAIBaseURL(base string) string {
	base = strings.TrimRight(cmp.Or(base, DefaultBaseURL), "/")
	if strings.HasSuffix(base, OpenAICompatPath) {
		return base
	}
	return base + OpenAICompatPath
}
