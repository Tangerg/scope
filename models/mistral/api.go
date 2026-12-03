package mistral

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"

	"github.com/go-resty/resty/v2"

	"github.com/Tangerg/scope/core/embedding"
	corevector "github.com/Tangerg/scope/core/vector"
	"github.com/Tangerg/scope/httpguard"
	"github.com/Tangerg/scope/httpguard/restapi"
)

type apiConfig struct {
	APIKey     string
	BaseURL    string
	HTTPClient *http.Client
}

func (a apiConfig) validate() error {
	if a.APIKey == "" {
		return errors.New("mistral: API key is required")
	}
	return nil
}

type api struct {
	http *resty.Client
}

func (a *api) embedding(ctx context.Context, request *embeddingRequest) (*embeddingResponse, error) {
	var result embeddingResponse
	if err := restapi.Exchange(a.http.R().SetContext(ctx).SetBody(request), http.MethodPost, "/embeddings", &result); err != nil {
		if errors.Is(err, corevector.ErrInvalidCoordinates) {
			return nil, fmt.Errorf("%w: mistral: decode embedding coordinates: %w", embedding.ErrInvalidResponse, err)
		}
		return nil, fmt.Errorf("mistral: embedding request: %w", err)
	}
	return &result, nil
}

func newAPI(ctx context.Context, config apiConfig) (*api, error) {
	if err := config.validate(); err != nil {
		return nil, err
	}
	baseURL := cmp.Or(config.BaseURL, DefaultBaseURL)
	client, err := restapi.New(ctx, restapi.Config{HTTPClient: config.HTTPClient, BaseURL: baseURL})
	if err != nil {
		return nil, err
	}
	client.SetAuthToken(config.APIKey).
		SetHeader("Content-Type", "application/json")
	return &api{http: client}, nil
}

type moderationRequest struct {
	Model string   `json:"model"`
	Input []string `json:"input"`
}

type moderationResponse struct {
	ID      string `json:"id"`
	Model   string `json:"model"`
	Results []struct {
		Categories     map[string]*bool    `json:"categories"`
		CategoryScores map[string]*float64 `json:"category_scores"`
	} `json:"results"`
}

func (a *api) moderation(ctx context.Context, req moderationRequest) (*moderationResponse, error) {
	var out moderationResponse
	if err := restapi.Exchange(a.http.R().SetContext(ctx).SetBody(req), http.MethodPost, "/moderations", &out); err != nil {
		return nil, fmt.Errorf("mistral: request failed: %w", err)
	}
	return &out, nil
}

func (a *api) chatCompletionStream(ctx context.Context, request *chatCompletionRequest) (io.ReadCloser, error) {
	response, err := a.http.R().
		SetContext(ctx).
		SetBody(request).
		SetDoNotParseResponse(true).
		Post("/chat/completions")
	if err != nil {
		return nil, fmt.Errorf("mistral: chat completion stream request: %w", err)
	}
	body := response.RawBody()
	if response.IsSuccess() {
		return body, nil
	}
	if body != nil {
		_ = body.Close()
	}
	return nil, responseError("chat completion stream", response)
}

func responseError(operation string, response *resty.Response) error {
	return fmt.Errorf("mistral: %s: %w", operation, httpguard.NewResponseError(response.StatusCode(), response.Header()))
}
