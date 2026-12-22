package cohere

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"net/http"

	"github.com/go-resty/resty/v2"

	"github.com/Tangerg/scope/core/embedding"
	"github.com/Tangerg/scope/core/rerank"
	corevector "github.com/Tangerg/scope/core/vector"
	"github.com/Tangerg/scope/httpguard/restapi"
)

const (
	defaultBaseURL = "https://api.cohere.com"
	embedPath      = "/v2/embed"
	rerankPath     = "/v2/rerank"

	embeddingTypeFloat = "float"
)

type apiConfig struct {
	APIKey     string
	BaseURL    string
	HTTPClient *http.Client
}

func (a apiConfig) validate() error {
	if a.APIKey == "" {
		return errors.New("cohere: APIKey is required")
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
	client, err := restapi.New(ctx, restapi.Config{HTTPClient: config.HTTPClient, BaseURL: cmp.Or(config.BaseURL, defaultBaseURL)})
	if err != nil {
		return nil, err
	}
	client.SetAuthToken(config.APIKey)
	return &api{http: client}, nil
}

type embeddingRequest struct {
	Model           string               `json:"model"`
	Texts           []string             `json:"texts"`
	InputType       EmbeddingInputType   `json:"input_type"`
	EmbeddingTypes  []string             `json:"embedding_types"`
	MaxTokens       *int                 `json:"max_tokens,omitzero"`
	OutputDimension *int64               `json:"output_dimension,omitzero"`
	Truncate        *EmbeddingTruncation `json:"truncate,omitzero"`
	Priority        *int                 `json:"priority,omitzero"`
}

type embeddingResponse struct {
	Embeddings *struct {
		Float []corevector.Coordinates[float64] `json:"float"`
	} `json:"embeddings"`
	Meta responseMeta `json:"meta"`
}

type rerankRequest struct {
	Model           string   `json:"model"`
	Query           string   `json:"query"`
	Documents       []string `json:"documents"`
	TopN            *int     `json:"top_n,omitzero"`
	MaxTokensPerDoc *int     `json:"max_tokens_per_doc,omitzero"`
	Priority        *int     `json:"priority,omitzero"`
}

type rerankResponse struct {
	ID      *string `json:"id"`
	Results []struct {
		Index          *int     `json:"index"`
		RelevanceScore *float64 `json:"relevance_score"`
	} `json:"results"`
	Meta responseMeta `json:"meta"`
}

func (a *api) embed(ctx context.Context, request *embeddingRequest) (*embeddingResponse, error) {
	response, _, err := restapi.Exchange[embeddingResponse](a.http.R().SetContext(ctx).SetBody(request), http.MethodPost, embedPath, embedding.ErrInvalidResponse)
	if err != nil {
		return nil, fmt.Errorf("cohere: embed: %w", err)
	}
	return response, nil
}

func (a *api) rerank(ctx context.Context, request *rerankRequest) (*rerankResponse, error) {
	response, _, err := restapi.Exchange[rerankResponse](a.http.R().SetContext(ctx).SetBody(request), http.MethodPost, rerankPath, rerank.ErrInvalidResponse)
	if err != nil {
		return nil, fmt.Errorf("cohere: rerank: %w", err)
	}
	return response, nil
}
