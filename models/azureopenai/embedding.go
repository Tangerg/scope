package azureopenai

import (
	"context"

	"github.com/Tangerg/scope/core/embedding"
	openaiprotocol "github.com/Tangerg/scope/models/protocol/openai"
)

const EmbeddingRequestExtensionKey = Provider + openaiprotocol.EmbeddingRequestExtensionSuffix

type EmbeddingModelConfig struct {
	Config
	DefaultOptions embedding.Options
	MaxRetries     *int
}

func (e EmbeddingModelConfig) protocol() (openaiprotocol.EmbeddingModelConfig, error) {
	endpoint, err := e.resolve()
	if err != nil {
		return openaiprotocol.EmbeddingModelConfig{}, err
	}
	return openaiprotocol.EmbeddingModelConfig{
		Provider: Provider,
		APIKey:   endpoint.apiKey, BaseURL: endpoint.baseURL, HTTPClient: endpoint.httpClient,
		DefaultOptions: e.DefaultOptions, MaxRetries: e.MaxRetries,
	}, nil
}

func (e EmbeddingModelConfig) Validate() error {
	config, err := e.protocol()
	if err != nil {
		return err
	}
	return config.Validate()
}

func NewEmbeddingModel(ctx context.Context, config EmbeddingModelConfig) (*openaiprotocol.EmbeddingModel, error) {
	binding, err := config.protocol()
	if err != nil {
		return nil, err
	}
	return openaiprotocol.NewEmbeddingModel(ctx, binding)
}
