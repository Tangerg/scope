package azureopenai

import (
	"context"

	"github.com/Tangerg/scope/core/image"
	openaiprotocol "github.com/Tangerg/scope/models/protocol/openai"
)

const ImageRequestExtensionKey = Provider + openaiprotocol.ImageRequestExtensionSuffix

type ImageModelConfig struct {
	Config
	DefaultOptions image.Options
}

func (i ImageModelConfig) resolve() (endpointConfig, error) {
	return i.resolveEndpoint(i.DefaultOptions.Validate)
}

func (i ImageModelConfig) Validate() error {
	_, err := i.resolve()
	return err
}

func NewImageModel(ctx context.Context, config ImageModelConfig) (*openaiprotocol.ImageModel, error) {
	endpoint, err := config.resolve()
	if err != nil {
		return nil, err
	}
	return openaiprotocol.NewImageModel(ctx, openaiprotocol.ImageModelConfig{
		Provider:       Provider,
		APIKey:         endpoint.apiKey,
		DefaultOptions: config.DefaultOptions,
		BaseURL:        endpoint.baseURL,
		HTTPClient:     endpoint.httpClient,
	})
}
