package cohere

import (
	"context"
	"errors"
	"fmt"
	"net/http"

	"github.com/Tangerg/scope/core/embedding"
	"github.com/Tangerg/scope/core/invocation"
	"github.com/Tangerg/scope/core/metadata"
)

// MaxTextsPerEmbedRequest is Cohere's limit for one request.
const MaxTextsPerEmbedRequest = 96

// EmbeddingRequestOptions holds the request fields of an embedding that Core
// does not have. It goes under [EmbeddingRequestExtensionKey]. InputType is
// required, in the defaults or in the request.
type EmbeddingRequestOptions struct {
	InputType EmbeddingInputType   `json:"input_type"`
	MaxTokens *int                 `json:"max_tokens,omitzero"`
	Truncate  *EmbeddingTruncation `json:"truncate,omitzero"`
	Priority  *int                 `json:"priority,omitzero"`
}

func (e EmbeddingRequestOptions) Validate() error {
	if err := e.InputType.Validate(); err != nil {
		return err
	}
	if e.Truncate != nil {
		if err := e.Truncate.Validate(); err != nil {
			return err
		}
	}
	if e.Priority != nil {
		return validateRequestPriority(*e.Priority)
	}
	return nil
}

type EmbeddingModelConfig struct {
	APIKey         string
	DefaultOptions embedding.Options
	BaseURL        string
	HTTPClient     *http.Client
}

func (e EmbeddingModelConfig) apiConfig() apiConfig {
	return apiConfig{APIKey: e.APIKey, BaseURL: e.BaseURL, HTTPClient: e.HTTPClient}
}

func (e EmbeddingModelConfig) Validate() error {
	if err := e.apiConfig().validate(); err != nil {
		return err
	}
	if err := e.DefaultOptions.Validate(); err != nil {
		return err
	}
	_, err := mapEmbeddingOptions(e.DefaultOptions)
	return err
}

var _ embedding.Model = (*EmbeddingModel)(nil)

type EmbeddingModel struct {
	api            *api
	defaultOptions embedding.Options
}

func NewEmbeddingModel(ctx context.Context, config EmbeddingModelConfig) (*EmbeddingModel, error) {
	if err := config.Validate(); err != nil {
		return nil, err
	}

	api, err := newAPI(ctx, config.apiConfig())
	if err != nil {
		return nil, err
	}

	return &EmbeddingModel{
		api:            api,
		defaultOptions: config.DefaultOptions.Clone(),
	}, nil
}

func (e *EmbeddingModel) buildAPIRequest(req *embedding.Request) (*embeddingRequest, error) {
	if len(req.Texts) > MaxTextsPerEmbedRequest {
		return nil, fmt.Errorf("cohere: embed accepts at most %d texts per call, got %d",
			MaxTextsPerEmbedRequest, len(req.Texts))
	}
	apiReq, err := mapEmbeddingOptions(req.Options)
	if err != nil {
		return nil, err
	}
	if apiReq.InputType == "" {
		return nil, errors.New("cohere: input_type is required in defaults or request options")
	}
	apiReq.Texts = req.Texts
	return apiReq, nil
}

func mapEmbeddingOptions(effectiveOptions embedding.Options) (*embeddingRequest, error) {
	options, found, err := effectiveOptions.Extensions.Decode[EmbeddingRequestOptions](EmbeddingRequestExtensionKey)
	if err != nil {
		return nil, err
	}
	if found {
		if err := options.Validate(); err != nil {
			return nil, err
		}
	}
	return &embeddingRequest{
		Model:                   effectiveOptions.Model,
		EmbeddingTypes:          []string{embeddingTypeFloat},
		OutputDimension:         effectiveOptions.Dimensions,
		EmbeddingRequestOptions: options,
	}, nil
}

// Cohere returns the embeddings in the order of the texts, without an index.
func (e *EmbeddingModel) buildResponse(apiResp *embeddingResponse, req *embedding.Request) (*embedding.Response, error) {
	if apiResp.Embeddings == nil {
		return nil, fmt.Errorf("%w: cohere: response requires embeddings", embedding.ErrInvalidResponse)
	}
	outputs := make([]*embedding.Output, len(req.Texts))
	for index, vector := range apiResp.Embeddings.Float {
		if err := embedding.PlaceOutput(outputs, index, vector, metadata.Map{}); err != nil {
			return nil, fmt.Errorf("cohere: embed response: %w", err)
		}
	}

	extra, err := apiResp.Meta.metadata()
	if err != nil {
		return nil, err
	}
	meta := &embedding.ResponseMetadata{Extra: extra}
	if tokens := apiResp.Meta.Tokens.InputTokens; tokens != nil {
		meta.Usage = &embedding.Usage{InputTokens: int64(*tokens)}
	}

	out := &embedding.Response{Outputs: outputs, Metadata: meta}
	if err := out.ValidateFor(req); err != nil {
		return nil, err
	}
	return out, nil
}

func (e *EmbeddingModel) Call(ctx context.Context, req *embedding.Request) (*embedding.Response, error) {
	req, err := req.Resolve(e.defaultOptions)
	if err != nil {
		return nil, &invocation.Failure{Kind: invocation.FailureNotExecuted, Cause: err}
	}

	apiReq, err := e.buildAPIRequest(req)
	if err != nil {
		return nil, &invocation.Failure{Kind: invocation.FailureNotExecuted, Cause: err}
	}

	apiResp, err := e.api.embed(ctx, apiReq)
	if err != nil {
		return nil, &invocation.Failure{Kind: invocation.FailureUnknown, Cause: err}
	}

	return e.buildResponse(apiResp, req)
}
