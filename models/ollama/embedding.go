package ollama

import (
	"context"
	"fmt"
	"net/http"

	"github.com/Tangerg/scope/core/embedding"
	"github.com/Tangerg/scope/core/invocation"
	"github.com/Tangerg/scope/core/metadata"
)

type EmbeddingModelConfig struct {
	DefaultOptions embedding.Options
	BaseURL        string
	HTTPClient     *http.Client
}

func (e EmbeddingModelConfig) Validate() error {
	if err := e.DefaultOptions.Validate(); err != nil {
		return fmt.Errorf("ollama: DefaultOptions: %w", err)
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

	api, err := newAPI(ctx, apiConfig{
		BaseURL:    config.BaseURL,
		HTTPClient: config.HTTPClient,
	})
	if err != nil {
		return nil, err
	}

	return &EmbeddingModel{
		api:            api,
		defaultOptions: config.DefaultOptions.Clone(),
	}, nil
}

func (e *EmbeddingModel) buildAPIRequest(req *embedding.Request) (*nativeEmbedRequest, error) {
	apiReq, err := mapEmbeddingOptions(req.Options)
	if err != nil {
		return nil, err
	}
	apiReq.Input = req.Texts
	return apiReq, nil
}

func mapEmbeddingOptions(options embedding.Options) (*nativeEmbedRequest, error) {
	native, _, err := options.Extensions.Decode[embedOptions](EmbeddingRequestExtensionKey)
	if err != nil {
		return nil, err
	}
	return &nativeEmbedRequest{Model: options.Model, Dimensions: options.Dimensions, embedOptions: native}, nil
}

// Ollama returns the embeddings in the order of the texts, without an index.
func (e *EmbeddingModel) buildResponse(apiResp *nativeEmbedResponse, req *embedding.Request) (*embedding.Response, error) {
	outputs := make([]*embedding.Output, len(req.Texts))
	for index, vec := range apiResp.Embeddings {
		if err := embedding.PlaceOutput(outputs, index, vec, metadata.Map{}); err != nil {
			return nil, fmt.Errorf("ollama: embed response: %w", err)
		}
	}

	meta := &embedding.ResponseMetadata{
		Model: apiResp.Model,
	}
	if apiResp.TotalDuration != nil {
		if err := meta.Extra.Set("ollama/total_duration_ns", *apiResp.TotalDuration); err != nil {
			return nil, err
		}
	}
	if apiResp.LoadDuration != nil {
		if err := meta.Extra.Set("ollama/load_duration_ns", *apiResp.LoadDuration); err != nil {
			return nil, err
		}
	}
	if apiResp.PromptEvalCount != nil {
		meta.Usage = &embedding.Usage{InputTokens: *apiResp.PromptEvalCount}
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

	apiResp, err := e.api.embed(ctx, *apiReq)
	if err != nil {
		return nil, &invocation.Failure{Kind: invocation.FailureUnknown, Cause: err}
	}

	return e.buildResponse(apiResp, req)
}
