package google

import (
	"cmp"
	"context"
	"fmt"
	"net/http"

	"github.com/go-resty/resty/v2"

	"github.com/Tangerg/scope/core/image"
	"github.com/Tangerg/scope/httpguard"
	"github.com/Tangerg/scope/httpguard/restapi"
)

const (
	// Inline high-resolution images have a larger wire budget than ordinary JSON.
	maxImageInteractionResponseBytes = 256 << 20
	imageInteractionsPath            = "/v1beta/interactions"
	imageAPIKeyHeader                = "x-goog-api-key"
	mediaTypeJSON                    = "application/json"
)

type imageTransport struct{ client *resty.Client }

func newImageTransport(ctx context.Context, config ImageModelConfig) (*imageTransport, error) {
	endpoint := cmp.Or(config.BaseURL, DefaultBaseURL)
	client, err := restapi.New(ctx, httpguard.Config{HTTPClient: config.HTTPClient, BaseURL: endpoint})
	if err != nil {
		return nil, err
	}
	client.SetHeader(imageAPIKeyHeader, config.APIKey)
	return &imageTransport{client: client}, nil
}

func (i *imageTransport) create(ctx context.Context, req *imageInteractionRequest) (*imageInteractionResponse, []byte, error) {
	request := i.client.R().SetContext(ctx).SetHeader("Accept", mediaTypeJSON).SetBody(req)
	document, _, err := restapi.Read(request, http.MethodPost, imageInteractionsPath, maxImageInteractionResponseBytes)
	if err != nil {
		return nil, nil, fmt.Errorf("google: image: create interaction: %w", err)
	}
	interaction, err := restapi.Decode[imageInteractionResponse](document, image.ErrInvalidResponse)
	if err != nil {
		return nil, nil, fmt.Errorf("google: image: create interaction: %w", err)
	}
	return interaction, document, nil
}
