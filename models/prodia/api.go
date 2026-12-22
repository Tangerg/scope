package prodia

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"net/http"

	"github.com/go-resty/resty/v2"

	"github.com/Tangerg/scope/core/metadata"
	"github.com/Tangerg/scope/httpguard"
	"github.com/Tangerg/scope/httpguard/restapi"
)

const defaultMaxOutputBytes = 32 << 20

type apiConfig struct {
	APIKey     string
	BaseURL    string
	HTTPClient *http.Client
}

func (a apiConfig) validate() error {
	if a.APIKey == "" {
		return errors.New("prodia: APIKey is required")
	}
	return nil
}

type api struct {
	http *resty.Client
}

func newAPI(ctx context.Context, config apiConfig) (*api, error) {
	if err := config.validate(); err != nil {
		return nil, err
	}
	baseURL := cmp.Or(config.BaseURL, DefaultBaseURL)
	client, err := restapi.New(ctx, restapi.Config{HTTPClient: config.HTTPClient, BaseURL: baseURL, MaxResponseBytes: defaultMaxOutputBytes})
	if err != nil {
		return nil, fmt.Errorf("prodia: HTTP client: %w", err)
	}
	client.SetHeader(headerAuthorization, authorizationBearerPrefix+config.APIKey)
	return &api{http: client}, nil
}

type jobRequest struct {
	Type string `json:"type"`
	jobOptions
}

// jobOptions carries the open config its job type defines.
type jobOptions struct {
	Config metadata.Map `json:"config"`
}

// Prodia's synchronous endpoint returns binary output when Accept selects an
// image media type; the model's open config remains a lossless JSON subtree.
func (a *api) job(ctx context.Context, req jobRequest, accept string) ([]byte, http.Header, error) {
	resp, err := a.http.R().
		SetContext(ctx).
		SetHeader(headerContentType, mediaTypeJSON).
		SetHeader(headerAccept, cmp.Or(accept, mediaTypeImage)).
		SetBody(req).
		Post(pathJob)
	if err != nil {
		return nil, nil, fmt.Errorf("prodia: request failed: %w", err)
	}
	if !resp.IsSuccess() {
		return nil, nil, fmt.Errorf("prodia: %w", httpguard.NewResponseError(resp.StatusCode(), resp.Header()))
	}
	return resp.Body(), resp.Header(), nil
}
