package nomic

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"net/http"

	"github.com/go-resty/resty/v2"

	"github.com/Tangerg/scope/core/embedding"
	corevector "github.com/Tangerg/scope/core/vector"
	"github.com/Tangerg/scope/httpguard/restapi"
)

type apiConfig struct {
	APIKey     string
	BaseURL    string
	HTTPClient *http.Client
}

func (a apiConfig) validate() error {
	if a.APIKey == "" {
		return errors.New("nomic: APIKey is required")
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
	client, err := restapi.New(ctx, restapi.Config{HTTPClient: config.HTTPClient, BaseURL: baseURL})
	if err != nil {
		return nil, err
	}
	client.SetAuthToken(config.APIKey).
		SetHeader("Content-Type", "application/json").
		SetHeader("Accept", "application/json")

	return &api{http: client}, nil
}

type embeddingRequest struct {
	Model          string   `json:"model"`
	Texts          []string `json:"texts"`
	Dimensionality *int64   `json:"dimensionality,omitzero"`
	embeddingOptions
}

type embeddingOptions struct {
	TaskType         *embeddingTask `json:"task_type,omitzero"`
	LongTextMode     *longTextMode  `json:"long_text_mode,omitzero"`
	MaxTokensPerText *int64         `json:"max_tokens_per_text,omitzero"`
}

type embeddingResponse struct {
	Embeddings []corevector.Coordinates[float64] `json:"embeddings"`
	Model      string                            `json:"model"`
	Usage      struct {
		PromptTokens *int64 `json:"prompt_tokens"`
		TotalTokens  *int64 `json:"total_tokens"`
	} `json:"usage"`
}

func (a *api) embedding(ctx context.Context, req embeddingRequest) (*embeddingResponse, error) {
	out, _, err := restapi.Exchange[embeddingResponse](a.http.R().SetContext(ctx).SetBody(req), http.MethodPost, "/embedding/text", embedding.ErrInvalidResponse)
	if err != nil {
		return nil, fmt.Errorf("nomic: request failed: %w", err)
	}
	return out, nil
}
