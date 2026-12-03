package google

import (
	"cmp"
	"context"
	"fmt"
	"slices"

	"github.com/go-resty/resty/v2"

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
	client, err := restapi.New(ctx, restapi.Config{HTTPClient: config.HTTPClient, BaseURL: endpoint, MaxResponseBytes: maxImageInteractionResponseBytes})
	if err != nil {
		return nil, err
	}
	client.
		SetHeader(imageAPIKeyHeader, config.APIKey).
		SetHeader("Content-Type", mediaTypeJSON)
	return &imageTransport{client: client}, nil
}

func (i *imageTransport) create(ctx context.Context, req *imageInteractionRequest) (*imageInteractionResponse, error) {

	var out imageInteractionResponse
	resp, err := i.client.R().
		SetContext(ctx).
		SetBody(req).
		SetResult(&out).
		Post(imageInteractionsPath)
	if err != nil {
		return nil, fmt.Errorf("google: image: create interaction: %w", err)
	}
	if !resp.IsSuccess() {
		return nil, fmt.Errorf("google: image: %w", httpguard.NewResponseError(resp.StatusCode(), resp.Header()))
	}
	out.Raw = slices.Clone(resp.Body())
	return &out, nil
}
