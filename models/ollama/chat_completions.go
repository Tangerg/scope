package ollama

import (
	"cmp"
	"context"
	"fmt"
	"net/http"
	"strings"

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
	APIKey         string
	DefaultOptions corechat.Options
	BaseURL        string
	HTTPClient     *http.Client
	MaxRetries     *int
}

func (c ChatCompletionsConfig) protocol() openai.ChatModelConfig {
	return openai.ChatModelConfig{APIKey: cmp.Or(c.APIKey, "ollama"), BaseURL: resolveOpenAIBaseURL(c.BaseURL), HTTPClient: c.HTTPClient, DefaultOptions: c.DefaultOptions, MaxRetries: c.MaxRetries}
}

func (c ChatCompletionsConfig) Validate() error {
	if err := c.protocol().Validate(); err != nil {
		return fmt.Errorf("ollama: %w", err)
	}
	return nil
}

func NewChatCompletions(ctx context.Context, config ChatCompletionsConfig) (*corechat.StreamModel, error) {
	if err := config.Validate(); err != nil {
		return nil, err
	}
	protocol, err := openai.NewChatCompletions(ctx, config.protocol(), openai.DialectConfig{Provider: Provider, TokenLimitField: openai.TokenLimitMaxTokens, RequestStreamUsage: true})
	if err != nil {
		return nil, fmt.Errorf("ollama: construct OpenAI-compatible chat: %w", err)
	}
	return corechat.NewStreamModel(protocol)
}

func resolveOpenAIBaseURL(base string) string {
	base = strings.TrimRight(cmp.Or(base, DefaultBaseURL), "/")
	if strings.HasSuffix(base, OpenAICompatPath) {
		return base
	}
	return base + OpenAICompatPath
}
