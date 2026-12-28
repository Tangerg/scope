package azureopenai

import (
	"context"

	"github.com/Tangerg/scope/core/transcription"
	openaiprotocol "github.com/Tangerg/scope/models/protocol/openai"
)

const TranscriptionRequestExtensionKey = Provider + openaiprotocol.TranscriptionRequestExtensionSuffix

type TranscriptionModelConfig struct {
	Config
	DefaultOptions transcription.Options
}

func (t TranscriptionModelConfig) resolve() (endpointConfig, error) {
	return t.resolveEndpoint(t.DefaultOptions.Validate)
}

func (t TranscriptionModelConfig) Validate() error {
	_, err := t.resolve()
	return err
}

func NewTranscriptionModel(ctx context.Context, config TranscriptionModelConfig) (*openaiprotocol.TranscriptionModel, error) {
	endpoint, err := config.resolve()
	if err != nil {
		return nil, err
	}
	return openaiprotocol.NewTranscriptionModel(ctx, openaiprotocol.TranscriptionModelConfig{
		Provider:       Provider,
		APIKey:         endpoint.apiKey,
		DefaultOptions: config.DefaultOptions,
		BaseURL:        endpoint.baseURL,
		HTTPClient:     endpoint.httpClient,
	})
}
