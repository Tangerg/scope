package stability

import (
	"context"
	"errors"
	"fmt"
	"net/http"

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
	return apiConfig{
		APIKey:     i.APIKey,
		BaseURL:    i.BaseURL,
		HTTPClient: i.HTTPClient,
	}
}

func (i ImageModelConfig) Validate() error {
	if err := i.apiConfig().validate(); err != nil {
		return err
	}
	if i.DefaultOptions.Model == "" {
		return errors.New("stability: DefaultOptions.Model is required")
	}
	if err := i.DefaultOptions.Validate(); err != nil {
		return err
	}
	_, _, err := mapImageOptions(i.DefaultOptions)
	return err
}

var _ image.Model = (*ImageModel)(nil)

// ImageModel wraps Stability AI's Stable Image / SD3 endpoints.
//
// Stability uses an aspect-ratio code ("1:1" / "16:9" / ...) rather
// than per-pixel W×H sizes — Core/Ultra render at a fixed total pixel
// budget. Scope's Width/Height options are intentionally NOT translated
// to an aspect ratio; set aspect_ratio under RequestExtensionKey when
// control is needed.
//
// [image.Options].Model selects Core, Ultra, or one exact SD 3.5 model;
// the adapter derives the official endpoint and request model field from it.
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

	return &ImageModel{
		api:            api,
		defaultOptions: config.DefaultOptions.Clone(),
	}, nil
}

func (i *ImageModel) buildAPIRequest(req *image.Request) (string, *generateRequest, error) {
	req, err := req.Resolve(i.defaultOptions)
	if err != nil {
		return "", nil, err
	}
	endpoint, apiReq, err := mapImageOptions(req.Options)
	if err != nil {
		return "", nil, err
	}
	apiReq.Prompt = req.Prompt
	return endpoint, apiReq, nil
}

func mapImageOptions(options image.Options) (string, *generateRequest, error) {
	switch {
	case options.Height != nil && options.Width != nil:
		return "", nil, errors.New("stability: image: unsupported options: height, width")
	case options.Height != nil:
		return "", nil, errors.New("stability: image: unsupported option: height")
	case options.Width != nil:
		return "", nil, errors.New("stability: image: unsupported option: width")
	}

	endpoint, wireModel, err := resolveModel(options.Model)
	if err != nil {
		return "", nil, err
	}
	native, _, err := options.Extensions.Decode[generateOptions](RequestExtensionKey)
	if err != nil {
		return "", nil, err
	}
	apiReq := &generateRequest{
		NegativePrompt:  options.NegativePrompt,
		Model:           wireModel,
		OutputFormat:    options.OutputFormat.Subtype(),
		Seed:            options.Seed,
		generateOptions: native,
	}
	if err := apiReq.validate(endpoint); err != nil {
		return "", nil, err
	}
	return endpoint, apiReq, nil
}

// Filtered bytes are a stand-in, not evidence of a successful generation.
func checkFinishReason(reason string) error {
	switch reason {
	case finishReasonSuccess:
		return nil
	case finishReasonContentFiltered:
		return &invocation.Failure{
			Kind:  invocation.FailureFailed,
			Cause: fmt.Errorf("stability: generation filtered by the content moderation system (finish_reason %s)", reason),
		}
	default:
		return fmt.Errorf("%w: stability: unrecognized finish_reason %q", image.ErrInvalidResponse, reason)
	}
}

// responseMetadata holds the reported facts Core does not model. The finish
// reason is not one of them: only a successful generation has a response.
type responseMetadata struct {
	Seed      *int64 `json:"seed,omitzero"`
	RequestID string `json:"request_id,omitempty"`
}

func (i *ImageModel) buildResponse(generated *generation, outputFormat string) (*image.Response, error) {
	if err := checkFinishReason(generated.FinishReason); err != nil {
		return nil, err
	}
	if generated.Seed != nil && (*generated.Seed < 0 || *generated.Seed > maximumSeed) {
		return nil, fmt.Errorf("%w: stability: invalid response seed %d", image.ErrInvalidResponse, *generated.Seed)
	}
	mimeType := mediaTypePNG
	if outputFormat != "" {
		mimeType = string(media.TopLevelImage.Type(outputFormat))
	}
	value, err := media.NewBytes(mimeType, generated.Image)
	if err != nil {
		return nil, fmt.Errorf("%w: stability: image: %w", image.ErrInvalidResponse, err)
	}
	output, err := image.NewOutput(value, metadata.Map{})
	if err != nil {
		return nil, err
	}
	meta := &image.ResponseMetadata{}
	if err := meta.Extra.Set(ResponseExtensionKey, responseMetadata{Seed: generated.Seed, RequestID: generated.requestID}); err != nil {
		return nil, err
	}
	return image.NewResponse([]*image.Output{output}, meta)
}

func (i *ImageModel) Call(ctx context.Context, req *image.Request) (*image.Response, error) {
	endpoint, apiReq, err := i.buildAPIRequest(req)
	if err != nil {
		return nil, &invocation.Failure{Kind: invocation.FailureNotExecuted, Cause: err}
	}

	generated, err := i.api.generate(ctx, endpoint, *apiReq)
	if err != nil {
		return nil, &invocation.Failure{Kind: invocation.FailureUnknown, Cause: err}
	}

	return i.buildResponse(generated, apiReq.OutputFormat)
}

func resolveModel(model string) (endpoint, wireModel string, err error) {
	switch model {
	case ModelCore:
		return endpointCore, "", nil
	case ModelUltra:
		return endpointUltra, "", nil
	case ModelSD3Point5Large, ModelSD3Point5LargeTurbo, ModelSD3Point5Medium, ModelSD3Point5Flash:
		return endpointSD3, model, nil
	default:
		return "", "", fmt.Errorf("stability: unsupported image model %q", model)
	}
}
