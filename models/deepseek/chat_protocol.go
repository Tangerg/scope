package deepseek

import (
	"cmp"
	"context"
	"fmt"
	"net/http"

	"github.com/Tangerg/scope/core/chat"
	openaiprotocol "github.com/Tangerg/scope/models/protocol/openai"
)

const (
	OpenAIStreamChunkExtensionKey = Provider + openaiprotocol.CompatibleStreamExtensionSuffix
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
		return fmt.Errorf("deepseek: %w", err)
	}
	if _, _, err := c.DefaultOptions.Extensions.Decode[RequestOptions](RequestExtensionKey); err != nil {
		return fmt.Errorf("deepseek: DefaultOptions: %w", err)
	}
	return nil
}

func (c ChatCompletionsConfig) protocol() openaiprotocol.ChatModelConfig {
	return openaiprotocol.ChatModelConfig{APIKey: c.APIKey, DefaultOptions: c.DefaultOptions, BaseURL: cmp.Or(c.BaseURL, BaseURL), HTTPClient: c.HTTPClient, MaxRetries: c.MaxRetries}
}

func NewChatCompletions(ctx context.Context, config ChatCompletionsConfig) (*chat.StreamModel, error) {
	if err := config.Validate(); err != nil {
		return nil, err
	}
	dialect := openaiprotocol.DialectConfig{
		Provider:                   Provider,
		PrepareRequest:             prepareRequest,
		TokenLimitField:            openaiprotocol.TokenLimitMaxTokens,
		NativeOutputFormat:         nativeOutputFormat,
		DisableRawRequestExtension: true,
		IgnoredOptions:             []openaiprotocol.ChatOption{openaiprotocol.ChatOptionPresencePenalty, openaiprotocol.ChatOptionFrequencyPenalty},
		Reasoning:                  openaiprotocol.TextReasoningConfig{Fields: []openaiprotocol.TextReasoningField{openaiprotocol.TextReasoningContent}, Replay: openaiprotocol.TextReasoningReplayAlways},
	}
	protocol, err := openaiprotocol.NewChatCompletions(ctx, config.protocol(), dialect)
	if err != nil {
		return nil, fmt.Errorf("deepseek: construct OpenAI-compatible chat: %w", err)
	}
	return chat.NewStreamModel(protocol)
}

func nativeOutputFormat(format chat.OutputFormatType) bool {
	return format == chat.OutputFormatText || format == chat.OutputFormatJSON
}
