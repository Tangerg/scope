package azureopenai

import (
	"context"

	"github.com/Tangerg/scope/core/speech"
	openaiprotocol "github.com/Tangerg/scope/models/protocol/openai"
)

const SpeechRequestExtensionKey = Provider + openaiprotocol.SpeechRequestExtensionSuffix

type SpeechModelConfig struct {
	Config
	DefaultOptions   speech.Options
	MaxResponseBytes speech.AudioByteLimit
}

func (s SpeechModelConfig) resolve() (endpointConfig, error) {
	return s.resolveEndpoint(s.DefaultOptions.Validate)
}

func (s SpeechModelConfig) Validate() error {
	_, err := s.resolve()
	return err
}

func NewSpeechModel(ctx context.Context, config SpeechModelConfig) (*openaiprotocol.SpeechModel, error) {
	endpoint, err := config.resolve()
	if err != nil {
		return nil, err
	}
	return openaiprotocol.NewSpeechModel(ctx, openaiprotocol.SpeechModelConfig{
		Provider:         Provider,
		APIKey:           endpoint.apiKey,
		DefaultOptions:   config.DefaultOptions,
		BaseURL:          endpoint.baseURL,
		HTTPClient:       endpoint.httpClient,
		MaxResponseBytes: config.MaxResponseBytes,
	})
}
