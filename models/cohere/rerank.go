package cohere

import (
	"context"
	jsonv2 "encoding/json/v2"
	"errors"
	"fmt"
	"net/http"

	"github.com/Tangerg/scope/core/invocation"
	"github.com/Tangerg/scope/core/rerank"
)

// RerankRequestOptions contains Cohere controls that do not alter Core's
// reranking result semantics. Each field is keyed by the name Cohere's own
// reference uses, so a caller reading those docs sets the key they read.
type RerankRequestOptions struct {
	MaxTokensPerDoc *int `json:"max_tokens_per_doc,omitzero"`
	Priority        *int `json:"priority,omitzero"`
}

func (r RerankRequestOptions) Validate() error {
	if r.Priority != nil {
		return validateRequestPriority(*r.Priority)
	}
	return nil
}

func (r *RerankRequestOptions) UnmarshalJSON(data []byte) error {
	type wireOptions RerankRequestOptions
	var decoded *wireOptions
	if err := jsonv2.Unmarshal(data, &decoded, jsonv2.RejectUnknownMembers(true)); err != nil {
		return fmt.Errorf("cohere: rerank options: %w", err)
	}
	if decoded == nil {
		return errors.New("cohere: rerank options must be an object")
	}
	value := RerankRequestOptions(*decoded)
	if err := value.Validate(); err != nil {
		return err
	}
	*r = value
	return nil
}

type RerankModelConfig struct {
	APIKey         string
	DefaultOptions rerank.Options
	BaseURL        string
	HTTPClient     *http.Client
}

func (r RerankModelConfig) apiConfig() apiConfig {
	return apiConfig{APIKey: r.APIKey, BaseURL: r.BaseURL, HTTPClient: r.HTTPClient}
}

func (r RerankModelConfig) Validate() error {
	if err := r.apiConfig().validate(); err != nil {
		return err
	}
	if err := r.DefaultOptions.Validate(); err != nil {
		return err
	}
	if _, _, err := r.DefaultOptions.Extensions.Decode[RerankRequestOptions](RerankRequestExtensionKey); err != nil {
		return fmt.Errorf("cohere: extension %q: %w", RerankRequestExtensionKey, err)
	}
	return nil
}

var _ rerank.Model = (*RerankModel)(nil)

type RerankModel struct {
	api            *api
	defaultOptions rerank.Options
}

func NewRerankModel(ctx context.Context, config RerankModelConfig) (*RerankModel, error) {
	if err := config.Validate(); err != nil {
		return nil, err
	}
	api, err := newAPI(ctx, config.apiConfig())
	if err != nil {
		return nil, err
	}
	return &RerankModel{api: api, defaultOptions: config.DefaultOptions.Clone()}, nil
}

func (r *RerankModel) buildAPIRequest(request *rerank.Request) (*rerankRequest, error) {
	effective := request.Options
	extension, _, err := effective.Extensions.Decode[RerankRequestOptions](RerankRequestExtensionKey)
	if err != nil {
		return nil, fmt.Errorf("cohere: decode rerank extension: %w", err)
	}
	apiRequest := &rerankRequest{
		Model:           effective.Model,
		Query:           request.Query,
		Documents:       request.Documents,
		MaxTokensPerDoc: extension.MaxTokensPerDoc,
		Priority:        extension.Priority,
	}
	if effective.TopK != nil && *effective.TopK > 0 {
		apiRequest.TopN = new(effective.ResultLimit(len(request.Documents)))
	}
	return apiRequest, nil
}

func (r *RerankModel) buildResponse(apiResponse *rerankResponse) (*rerank.Response, error) {
	results := make([]*rerank.Result, len(apiResponse.Results))
	for position, item := range apiResponse.Results {
		if item.Index == nil || item.RelevanceScore == nil {
			return nil, fmt.Errorf("%w: cohere: rerank result %d requires index and relevance_score", rerank.ErrInvalidResponse, position)
		}
		result, err := rerank.NewResult(*item.Index, rerank.Score(*item.RelevanceScore))
		if err != nil {
			return nil, err
		}
		results[position] = result
	}

	extra, err := apiResponse.Meta.metadata()
	if err != nil {
		return nil, err
	}
	if apiResponse.ID != nil {
		if err := extra.Set(RerankRequestIDMetadataKey, *apiResponse.ID); err != nil {
			return nil, err
		}
	}
	responseMetadata := &rerank.ResponseMetadata{Extra: extra}
	if tokens := apiResponse.Meta.Tokens.InputTokens; tokens != nil {
		responseMetadata.Usage = &rerank.Usage{InputTokens: int64(*tokens)}
	}
	return rerank.NewResponse(results, responseMetadata)
}

func (r *RerankModel) Call(ctx context.Context, request *rerank.Request) (*rerank.Response, error) {
	if err := request.Validate(); err != nil {
		return nil, &invocation.Failure{Kind: invocation.FailureNotExecuted, Cause: err}
	}
	options, err := r.defaultOptions.Resolve(request.Options)
	if err != nil {
		return nil, &invocation.Failure{Kind: invocation.FailureNotExecuted, Cause: err}
	}
	effectiveRequest := *request
	effectiveRequest.Options = options
	request = &effectiveRequest
	apiRequest, err := r.buildAPIRequest(request)
	if err != nil {
		return nil, &invocation.Failure{Kind: invocation.FailureNotExecuted, Cause: err}
	}
	apiResponse, err := r.api.rerank(ctx, apiRequest)
	if err != nil {
		return nil, &invocation.Failure{Kind: invocation.FailureUnknown, Cause: err}
	}
	response, err := r.buildResponse(apiResponse)
	if err != nil {
		return nil, err
	}
	if err := response.ValidateFor(request); err != nil {
		return nil, err
	}
	return response, nil
}
