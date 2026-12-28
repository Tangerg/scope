package alibaba

import (
	"cmp"
	"context"
	"fmt"
	"net/http"

	"github.com/Tangerg/scope/core/embedding"
	openaiprotocol "github.com/Tangerg/scope/models/protocol/openai"
)

const EmbeddingRequestExtensionKey = Provider + openaiprotocol.EmbeddingRequestExtensionSuffix

type EmbeddingModelConfig struct {
	APIKey         string
	DefaultOptions embedding.Options
	BaseURL        string
	HTTPClient     *http.Client
	MaxRetries     *int
}

func (e EmbeddingModelConfig) Validate() error {
	if err := e.protocol().Validate(); err != nil {
		return fmt.Errorf("alibaba: %w", err)
	}
	return nil
}

func (e EmbeddingModelConfig) protocol() openaiprotocol.EmbeddingModelConfig {
	return openaiprotocol.EmbeddingModelConfig{
		Provider:       Provider,
		APIKey:         e.APIKey,
		DefaultOptions: e.DefaultOptions,
		BaseURL:        cmp.Or(e.BaseURL, BaseURLChina),
		HTTPClient:     e.HTTPClient,
		MaxRetries:     e.MaxRetries,
	}
}

func NewEmbeddingModel(ctx context.Context, config EmbeddingModelConfig) (*openaiprotocol.EmbeddingModel, error) {
	if err := config.Validate(); err != nil {
		return nil, err
	}
	return openaiprotocol.NewEmbeddingModel(ctx, config.protocol())
}
