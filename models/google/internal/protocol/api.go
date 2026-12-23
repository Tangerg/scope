package protocol

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"net/http"

	"google.golang.org/genai"

	"github.com/Tangerg/scope/core/invocation"
	"github.com/Tangerg/scope/core/metadata"
	"github.com/Tangerg/scope/httpguard"
)

// Speech models and some preview models exist only in v1beta, not in v1, which
// the SDK selects.
const geminiAPIVersion = "v1beta"

type ClientConfig struct {
	APIKey string

	// The zero value selects the Gemini API.
	Backend genai.Backend

	// Project and Location are required for Vertex AI.
	Project string

	Location string

	BaseURL string
	// An empty APIVersion selects v1beta for Gemini and the default of the SDK
	// for Vertex AI.
	APIVersion string

	HTTPClient *http.Client
}

func validateBinding(provider string, client ClientConfig) error {
	if err := metadata.ValidateExtensionNamespace(provider); err != nil {
		return fmt.Errorf("google: Provider: %w", err)
	}
	return client.Validate()
}

func (c ClientConfig) Validate() error {
	if c.Backend == genai.BackendVertexAI {
		if c.Project == "" {
			return errors.New("google: Vertex AI project is required")
		}
		if c.Location == "" {
			return errors.New("google: Vertex AI location is required")
		}
		return nil
	}
	if c.APIKey == "" {
		return errors.New("google: APIKey is required")
	}
	return nil
}

type api struct {
	config genai.ClientConfig
}

func newAPI(ctx context.Context, config ClientConfig) (*api, error) {
	resolved, err := config.resolve(ctx)
	if err != nil {
		return nil, err
	}
	return &api{config: resolved}, nil
}

func (c ClientConfig) resolve(ctx context.Context) (genai.ClientConfig, error) {
	if err := c.Validate(); err != nil {
		return genai.ClientConfig{}, err
	}

	clientCfg := &genai.ClientConfig{
		Backend:  cmp.Or(c.Backend, genai.BackendGeminiAPI),
		APIKey:   c.APIKey,
		Project:  c.Project,
		Location: c.Location,
		HTTPOptions: genai.HTTPOptions{
			BaseURL:    c.BaseURL,
			APIVersion: c.APIVersion,
		},
	}
	if clientCfg.Backend == genai.BackendGeminiAPI {
		clientCfg.HTTPOptions.APIVersion = cmp.Or(c.APIVersion, geminiAPIVersion)
	}
	if c.HTTPClient != nil {
		clientCfg.HTTPClient = new(*c.HTTPClient)
	}

	client, err := genai.NewClient(ctx, clientCfg)
	if err != nil {
		return genai.ClientConfig{}, err
	}
	resolved := client.ClientConfig()
	resolved.HTTPClient, err = httpguard.New(ctx, httpguard.Config{HTTPClient: resolved.HTTPClient, BaseURL: resolved.HTTPOptions.BaseURL})
	if err != nil {
		return genai.ClientConfig{}, err
	}
	return resolved, nil
}

// The SDK drops the response headers of a failed request.
func (a *api) nativeClient(ctx context.Context, capture *nativeResponseTransport) (*genai.Client, error) {
	clientConfig := a.config
	clientConfig.HTTPOptions.Headers = clientConfig.HTTPOptions.Headers.Clone()
	httpClient := *clientConfig.HTTPClient
	capture.next = httpClient.Transport
	if capture.next == nil {
		capture.next = http.DefaultTransport
	}
	httpClient.Transport = capture
	clientConfig.HTTPClient = &httpClient
	if clientConfig.Backend == genai.BackendGeminiAPI {
		clientConfig.Project, clientConfig.Location = "", ""
	}
	return genai.NewClient(ctx, &clientConfig)
}

func (a *api) embedding(ctx context.Context, request *embeddingRequest) (*nativeEmbeddingResponse, error) {
	if err := request.configure(a.config.Backend); err != nil {
		return nil, &invocation.Failure{Kind: invocation.FailureNotExecuted, Cause: err}
	}
	response := &nativeEmbeddingResponse{}
	capture := &nativeResponseTransport{admit: response.admit, request: request}
	client, err := a.nativeClient(ctx, capture)
	if err != nil {
		return nil, &invocation.Failure{Kind: invocation.FailureNotExecuted, Cause: err}
	}
	if _, err := client.Models.EmbedContent(ctx, request.model, request.contents, request.config); err != nil {
		kind := invocation.FailureNotExecuted
		if request.dispatched {
			kind = invocation.FailureUnknown
		}
		return nil, &invocation.Failure{Kind: kind, Cause: capture.responseError(err)}
	}
	return response, nil
}

func (a *api) countTokens(ctx context.Context, modelName string, contents []*genai.Content, config *genai.CountTokensConfig) (*genai.CountTokensResponse, error) {
	capture := &nativeResponseTransport{admit: admitTokenCount}
	client, err := a.nativeClient(ctx, capture)
	if err != nil {
		return nil, err
	}
	response, err := client.Models.CountTokens(ctx, modelName, contents, config)
	if err != nil {
		return nil, capture.responseError(err)
	}
	return response, nil
}

func wrapError(err error) error {
	if err == nil {
		return nil
	}
	if _, ok := errors.AsType[*httpguard.ResponseError](err); ok {
		return err
	}
	apiErr, ok := errors.AsType[genai.APIError](err)
	if !ok {
		return err
	}
	return newResponseError(err, apiErr.Code, nil)
}
