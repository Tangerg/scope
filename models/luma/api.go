package luma

import (
	"cmp"
	"context"
	jsonv2 "encoding/json/v2"
	"errors"
	"fmt"
	"net/http"

	lumaagents "github.com/lumalabs/luma-agents-go"
	lumaoption "github.com/lumalabs/luma-agents-go/option"

	"github.com/Tangerg/scope/core/image"
	"github.com/Tangerg/scope/httpguard"
)

type apiConfig struct {
	APIKey     string
	BaseURL    string
	HTTPClient *http.Client
}

func (a apiConfig) validate() error {
	if a.APIKey == "" {
		return errors.New("luma: APIKey is required")
	}
	return nil
}

// The SDK's default client factory is private; an origin-bound client must
// preserve its header wait limit without imposing a deadline on response bodies.
func (a apiConfig) httpClient() *http.Client {
	if a.HTTPClient != nil {
		return a.HTTPClient
	}
	transport := http.DefaultTransport
	if standard, ok := transport.(*http.Transport); ok && standard != nil {
		owned := standard.Clone()
		owned.ResponseHeaderTimeout = defaultResponseHeaderTimeout
		transport = owned
	}
	return &http.Client{Transport: transport}
}

type api struct {
	client *lumaagents.Client
}

func newAPI(ctx context.Context, config apiConfig) (*api, error) {
	if err := config.validate(); err != nil {
		return nil, err
	}
	baseURL := cmp.Or(config.BaseURL, DefaultBaseURL)
	boundClient, err := httpguard.New(ctx, httpguard.Config{HTTPClient: config.httpClient(), BaseURL: baseURL})
	if err != nil {
		return nil, fmt.Errorf("luma: HTTP client: %w", err)
	}
	requestOptions := []lumaoption.RequestOption{
		lumaoption.WithAuthToken(config.APIKey),
		lumaoption.WithBaseURL(baseURL),
		lumaoption.WithHTTPClient(boundClient),
		lumaoption.WithMiddleware(httpguard.ResponseBodyLimit(httpguard.DefaultMaxJSONResponseBytes).Apply),
	}
	return &api{client: lumaagents.NewClient(requestOptions...)}, nil
}

func (a *api) createGeneration(ctx context.Context, params lumaagents.GenerationNewParams) (*lumaagents.Generation, error) {
	generation, err := a.exchange(func(into lumaoption.RequestOption) error {
		_, err := a.client.Generations.New(ctx, params, into)
		return err
	})
	if err != nil {
		return nil, err
	}
	if generation.ID == "" {
		return nil, fmt.Errorf("%w: luma: generation response requires id", image.ErrInvalidResponse)
	}
	return generation, nil
}

func (a *api) getGeneration(ctx context.Context, generationID string) (*lumaagents.Generation, error) {
	generation, err := a.exchange(func(into lumaoption.RequestOption) error {
		_, err := a.client.Generations.Get(ctx, httpguard.PathSegment(generationID), into)
		return err
	})
	if err != nil {
		return nil, err
	}
	if generation.ID != generationID {
		return nil, fmt.Errorf("%w: luma: polled generation id %q differs from submitted id %q", image.ErrInvalidResponse, generation.ID, generationID)
	}
	return generation, nil
}

// exchange takes the body from the SDK, whose own decoding reports a success
// that is not a generation like a failed transport.
func (a *api) exchange(send func(into lumaoption.RequestOption) error) (*lumaagents.Generation, error) {
	var body []byte
	if err := send(lumaoption.WithResponseBodyInto(&body)); err != nil {
		return nil, err
	}
	var generation *lumaagents.Generation
	if err := jsonv2.Unmarshal(body, &generation); err != nil {
		return nil, fmt.Errorf("%w: luma: decode generation: %w", image.ErrInvalidResponse, err)
	}
	if generation == nil {
		return nil, fmt.Errorf("%w: luma: generation response must be an object", image.ErrInvalidResponse)
	}
	return generation, nil
}
