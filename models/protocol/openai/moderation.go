package openai

import (
	"context"
	"fmt"
	"net/http"
	"strings"

	"github.com/openai/openai-go/v4"

	"github.com/Tangerg/scope/core/invocation"
	"github.com/Tangerg/scope/core/metadata"
	"github.com/Tangerg/scope/core/moderation"
)

type ModerationModelConfig struct {
	Provider       string
	APIKey         string
	DefaultOptions moderation.Options
	BaseURL        string
	HTTPClient     *http.Client
}

func (m ModerationModelConfig) Validate() error {
	if err := validateBinding(m.Provider, apiConfig{APIKey: m.APIKey, BaseURL: m.BaseURL}); err != nil {
		return err
	}
	if err := m.DefaultOptions.Validate(); err != nil {
		return err
	}
	_, err := mapModerationOptions(m.Provider, m.DefaultOptions)
	return err
}

var _ moderation.Model = (*ModerationModel)(nil)

type ModerationModel struct {
	api            *api
	provider       string
	defaultOptions moderation.Options
}

func NewModerationModel(ctx context.Context, config ModerationModelConfig) (*ModerationModel, error) {
	if err := config.Validate(); err != nil {
		return nil, err
	}

	api, err := newAPI(ctx, apiConfig{
		APIKey:     config.APIKey,
		BaseURL:    config.BaseURL,
		HTTPClient: config.HTTPClient,
	})
	if err != nil {
		return nil, err
	}

	return &ModerationModel{
		api:            api,
		provider:       config.Provider,
		defaultOptions: config.DefaultOptions.Clone(),
	}, nil
}

// Moderation request fields Core owns.
const (
	moderationFieldModel = "model"
	moderationFieldInput = "input"
)

func (m *ModerationModel) buildAPIModerationRequest(req *moderation.Request) (*openai.ModerationNewParams, error) {
	effectiveOptions, err := m.defaultOptions.Resolve(req.Options)
	if err != nil {
		return nil, err
	}
	params, err := mapModerationOptions(m.provider, effectiveOptions)
	if err != nil {
		return nil, err
	}
	params.Input = openai.ModerationNewParamsInputUnion{OfStringArray: req.Texts}
	return params, nil
}

func mapModerationOptions(provider string, options moderation.Options) (*openai.ModerationNewParams, error) {
	fields, err := decodeRequestFields(options.Extensions, provider+ModerationRequestExtensionSuffix, moderationFieldModel, moderationFieldInput)
	if err != nil {
		return nil, err
	}
	params := &openai.ModerationNewParams{Model: options.Model}
	params.SetExtraFields(fields)
	return params, nil
}

type moderationResponse struct {
	ID      string `json:"id"`
	Model   string `json:"model"`
	Results []struct {
		Categories map[string]*bool    `json:"categories"`
		Scores     map[string]*float64 `json:"category_scores"`
	} `json:"results"`
}

func (m *ModerationModel) buildModerationResponse(resp *moderationResponse, req *moderation.Request) (*moderation.Response, error) {
	outputs := make([]*moderation.Output, 0, len(resp.Results))

	for _, item := range resp.Results {
		if item.Categories == nil || item.Scores == nil {
			return nil, fmt.Errorf("%w: openai: moderation requires categories and category_scores", moderation.ErrInvalidResponse)
		}
		if len(item.Categories) != len(item.Scores) {
			return nil, fmt.Errorf("%w: openai: category flags and scores do not match", moderation.ErrInvalidResponse)
		}
		cats := make(moderation.Categories, len(item.Categories))
		for category, flagged := range item.Categories {
			score := item.Scores[category]
			if flagged == nil || score == nil {
				return nil, fmt.Errorf("%w: openai: category %q requires a flag and score", moderation.ErrInvalidResponse, category)
			}
			name := strings.ReplaceAll(strings.ReplaceAll(category, "/", "_"), "-", "_")
			if _, exists := cats[name]; exists {
				return nil, fmt.Errorf("%w: openai: category %q collides after normalization", moderation.ErrInvalidResponse, category)
			}
			cats[name] = moderation.Verdict{Flagged: *flagged, Score: *score}
		}

		output, err := moderation.NewOutput(cats, metadata.Map{})
		if err != nil {
			return nil, err
		}

		outputs = append(outputs, output)
	}

	meta := &moderation.ResponseMetadata{
		ID:    resp.ID,
		Model: resp.Model,
	}

	out := &moderation.Response{Outputs: outputs, Metadata: meta}
	if err := out.ValidateFor(req); err != nil {
		return nil, err
	}
	return out, nil
}

func (m *ModerationModel) Call(ctx context.Context, req *moderation.Request) (*moderation.Response, error) {
	if err := req.Validate(); err != nil {
		return nil, &invocation.Failure{Kind: invocation.FailureNotExecuted, Cause: err}
	}

	apiReq, err := m.buildAPIModerationRequest(req)
	if err != nil {
		return nil, &invocation.Failure{Kind: invocation.FailureNotExecuted, Cause: err}
	}

	apiResp, err := m.api.moderation(ctx, *apiReq)
	if err != nil {
		return nil, &invocation.Failure{Kind: invocation.FailureUnknown, Cause: err}
	}

	return m.buildModerationResponse(apiResp, req)
}
