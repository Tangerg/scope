package voyage

import (
	"context"
	"fmt"
	"net/http"

	"github.com/Tangerg/scope/core/embedding"
	"github.com/Tangerg/scope/core/invocation"
	"github.com/Tangerg/scope/core/metadata"
)

// MaxTextsPerEmbedRequest is Voyage's limit for one request. Voyage itself
// checks the limit in tokens, which depends on the model.
const MaxTextsPerEmbedRequest = 1000

const embeddingDtypeFloat = "float"

type EmbeddingModelConfig struct {
	APIKey         string
	DefaultOptions embedding.Options

	BaseURL    string
	HTTPClient *http.Client
}

func (e EmbeddingModelConfig) apiConfig() apiConfig {
	return apiConfig{
		APIKey:     e.APIKey,
		BaseURL:    e.BaseURL,
		HTTPClient: e.HTTPClient,
	}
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
		return nil, fmt.Errorf("voyage: embed accepts at most %d texts per call, got %d",
			MaxTextsPerEmbedRequest, len(req.Texts))
	}
	apiReq, err := mapEmbeddingOptions(req.Options)
	if err != nil {
		return nil, err
	}
	apiReq.Input = req.Texts
	return apiReq, nil
}

func mapEmbeddingOptions(effectiveOptions embedding.Options) (*embeddingRequest, error) {
	options, _, err := effectiveOptions.Extensions.Decode[embeddingOptions](EmbeddingRequestExtensionKey)
	if err != nil {
		return nil, err
	}
	if options.InputType != nil {
		if err := options.InputType.validate(); err != nil {
			return nil, err
		}
	}
	return &embeddingRequest{
		Model:            effectiveOptions.Model,
		OutputDimension:  effectiveOptions.Dimensions,
		OutputDtype:      embeddingDtypeFloat,
		embeddingOptions: options,
	}, nil
}

func (e *EmbeddingModel) buildResponse(apiResp *embeddingResponse, req *embedding.Request) (*embedding.Response, error) {
	outputs := make([]*embedding.Output, len(req.Texts))
	for position, item := range apiResp.Data {
		if item.Index == nil {
			return nil, fmt.Errorf("%w: voyage: embedding result %d requires an index", embedding.ErrInvalidResponse, position)
		}
		if err := embedding.PlaceOutput(outputs, *item.Index, item.Embedding, metadata.Map{}); err != nil {
			return nil, fmt.Errorf("voyage: embedding response: %w", err)
		}
	}

	meta := &embedding.ResponseMetadata{Model: apiResp.Model}
	if apiResp.Usage.TotalTokens != nil {
		meta.Usage = &embedding.Usage{InputTokens: *apiResp.Usage.TotalTokens}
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

	apiResp, err := e.api.embedding(ctx, *apiReq)
	if err != nil {
		return nil, &invocation.Failure{Kind: invocation.FailureUnknown, Cause: err}
	}

	return e.buildResponse(apiResp, req)
}
