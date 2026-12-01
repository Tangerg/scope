package azureopenai

import (
	"context"

	"github.com/Tangerg/scope/core/embedding"
	"github.com/Tangerg/scope/models/protocol/openai"
)

// EmbeddingRequestExtensionKey holds the provider-native embedding request fields Core does not
// represent; fields Core owns are rejected rather than overridden.
const EmbeddingRequestExtensionKey = Provider + openai.EmbeddingRequestExtensionSuffix

type EmbeddingModelConfig struct {
	Config
	DefaultOptions embedding.Options
	MaxRetries     *int
}

func (e EmbeddingModelConfig) protocol() (openai.EmbeddingModelConfig, error) {
	endpoint, err := e.resolve()
	if err != nil {
		return openai.EmbeddingModelConfig{}, err
	}
	return openai.EmbeddingModelConfig{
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

func NewEmbeddingModel(ctx context.Context, config EmbeddingModelConfig) (*openai.EmbeddingModel, error) {
	binding, err := config.protocol()
	if err != nil {
		return nil, err
	}
	return openai.NewEmbeddingModel(ctx, binding)
}
