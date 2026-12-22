package prodia

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"net/http"
	"strings"

	"github.com/Tangerg/scope/core/image"
	"github.com/Tangerg/scope/core/invocation"
	"github.com/Tangerg/scope/core/media"
	"github.com/Tangerg/scope/core/metadata"
)

type ImageModelConfig struct {
	APIKey         string
	DefaultOptions image.Options
	BaseURL        string
	HTTPClient     *http.Client
}

func (i ImageModelConfig) apiConfig() apiConfig {
	return apiConfig{APIKey: i.APIKey, BaseURL: i.BaseURL, HTTPClient: i.HTTPClient}
}

func (i ImageModelConfig) Validate() error {
	if err := i.apiConfig().validate(); err != nil {
		return err
	}
	if i.DefaultOptions.Model == "" {
		return errors.New("prodia: DefaultOptions.Model is required")
	}
	if err := i.DefaultOptions.Validate(); err != nil {
		return err
	}
	_, err := newJobRequest(i.DefaultOptions, "")
	return err
}

var _ image.Model = (*ImageModel)(nil)

// ImageModel wraps Prodia's /v2/job inference endpoint. Model id
// ([image.Options].Model) carries the full Prodia type, e.g.
// "inference.flux.dev.txt2img.v1". Core owns the prompt, model, dimensions,
// negative prompt, and seed. The native config extension accepts provider-only
// options such as sampler and steps; duplicate Core fields are rejected.
type ImageModel struct {
	api            *api
	defaultOptions image.Options
}

func NewImageModel(ctx context.Context, config ImageModelConfig) (*ImageModel, error) {
	if err := config.Validate(); err != nil {
		return nil, err
	}
	api, err := newAPI(ctx, config.apiConfig())
	if err != nil {
		return nil, err
	}
	return &ImageModel{api: api, defaultOptions: config.DefaultOptions.Clone()}, nil
}

func (i *ImageModel) Call(ctx context.Context, req *image.Request) (*image.Response, error) {
	if err := req.Validate(); err != nil {
		return nil, &invocation.Failure{Kind: invocation.FailureNotExecuted, Cause: err}
	}
	effectiveOptions, err := i.defaultOptions.Resolve(req.Options)
	if err != nil {
		return nil, &invocation.Failure{Kind: invocation.FailureNotExecuted, Cause: err}
	}
	apiReq, err := newJobRequest(effectiveOptions, req.Prompt)
	if err != nil {
		return nil, &invocation.Failure{Kind: invocation.FailureNotExecuted, Cause: err}
	}
	accept := string(effectiveOptions.OutputFormat)
	body, hdr, err := i.api.job(ctx, *apiReq, accept)
	if err != nil {
		return nil, &invocation.Failure{Kind: invocation.FailureUnknown, Cause: err}
	}
	return newJobResponse(apiReq.Type, body, hdr.Get(headerContentType), accept)
}

func newJobRequest(options image.Options, prompt string) (*jobRequest, error) {
	switch options.OutputFormat {
	case "", mediaTypeJPEG, mediaTypePNG, mediaTypeWebP:
	default:
		return nil, errors.New("prodia: image: output_format must be image/jpeg, image/png, or image/webp")
	}
	if !strings.Contains(options.Model, textToImageJobSegment) {
		return nil, errors.New("prodia: image model requires a text-to-image job type containing .txt2img")
	}
	native, _, err := options.Extensions.Decode[jobOptions](ImageRequestExtensionKey)
	if err != nil {
		return nil, err
	}
	if err := native.Config.SetCoreFields(
		metadata.CoreField{Name: fieldPrompt, Value: prompt},
		metadata.CoreField{Name: fieldNegativePrompt, Value: options.NegativePrompt},
		metadata.CoreField{Name: fieldWidth, Value: options.Width},
		metadata.CoreField{Name: fieldHeight, Value: options.Height},
		metadata.CoreField{Name: fieldSeed, Value: options.Seed},
	); err != nil {
		return nil, fmt.Errorf("prodia: extension %q config: %w", ImageRequestExtensionKey, err)
	}
	return &jobRequest{Type: options.Model, jobOptions: native}, nil
}

func newJobResponse(jobType string, body []byte, contentType, accept string) (*image.Response, error) {
	value, err := media.NewBytes(cmp.Or(contentType, accept, mediaTypeBinary), body)
	if err != nil {
		return nil, fmt.Errorf("%w: prodia: job output: %w", image.ErrInvalidResponse, err)
	}
	output, err := image.NewOutput(value, metadata.Map{})
	if err != nil {
		return nil, err
	}
	metadata := &image.ResponseMetadata{}
	if err := metadata.Extra.Set(metadataJobType, jobType); err != nil {
		return nil, err
	}
	return image.NewResponse([]*image.Output{output}, metadata)
}
