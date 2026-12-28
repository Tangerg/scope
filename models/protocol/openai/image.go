package openai

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"net/http"
	"time"

	sdkopenai "github.com/openai/openai-go/v4"

	"github.com/Tangerg/scope/core/image"
	"github.com/Tangerg/scope/core/invocation"
	"github.com/Tangerg/scope/core/media"
	"github.com/Tangerg/scope/core/metadata"
)

const (
	imageFieldModel          = "model"
	imageFieldPrompt         = "prompt"
	imageFieldNegativePrompt = "negative_prompt"
	imageFieldWidth          = "width"
	imageFieldHeight         = "height"
	imageFieldSeed           = "seed"
	imageFieldOutputFormat   = "output_format"
	imageFieldSize           = "size"
	imageFieldStream         = "stream"
	imageFieldPartialImages  = "partial_images"
)

type ImageModelConfig struct {
	Provider       string
	APIKey         string
	DefaultOptions image.Options
	BaseURL        string
	HTTPClient     *http.Client
}

func (i ImageModelConfig) Validate() error {
	if err := validateBinding(i.Provider, apiConfig{APIKey: i.APIKey, BaseURL: i.BaseURL}); err != nil {
		return err
	}
	if err := i.DefaultOptions.Validate(); err != nil {
		return err
	}
	_, err := mapImageOptions(i.Provider, i.DefaultOptions)
	return err
}

var _ image.Model = (*ImageModel)(nil)

type ImageModel struct {
	api            *api
	provider       string
	defaultOptions image.Options
}

func NewImageModel(ctx context.Context, config ImageModelConfig) (*ImageModel, error) {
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

	return &ImageModel{
		api:            api,
		provider:       config.Provider,
		defaultOptions: config.DefaultOptions.Clone(),
	}, nil
}

func (i *ImageModel) buildAPIImageRequest(req *image.Request) (*sdkopenai.ImageGenerateParams, error) {
	req, err := req.Resolve(i.defaultOptions)
	if err != nil {
		return nil, err
	}
	params, err := mapImageOptions(i.provider, req.Options)
	if err != nil {
		return nil, err
	}
	params.Prompt = req.Prompt
	return params, nil
}

func mapImageOptions(provider string, effectiveOptions image.Options) (*sdkopenai.ImageGenerateParams, error) {
	if rejectUnsupportedOptionsErr := rejectUnsupportedOptions("openai: image", map[string]bool{
		imageFieldNegativePrompt: effectiveOptions.NegativePrompt != "",
		imageFieldSeed:           effectiveOptions.Seed != nil,
	}); rejectUnsupportedOptionsErr != nil {
		return nil, rejectUnsupportedOptionsErr
	}
	if (effectiveOptions.Width == nil) != (effectiveOptions.Height == nil) {
		return nil, errors.New("openai: image: width and height must be set together")
	}

	fields, err := decodeRequestFields(effectiveOptions.Extensions, provider+ImageRequestExtensionSuffix,
		imageFieldModel, imageFieldPrompt, imageFieldNegativePrompt, imageFieldWidth, imageFieldHeight,
		imageFieldSeed, imageFieldOutputFormat, imageFieldSize, imageFieldStream, imageFieldPartialImages)
	if err != nil {
		return nil, err
	}
	params := &sdkopenai.ImageGenerateParams{}
	params.SetExtraFields(fields)

	params.Model = effectiveOptions.Model

	if effectiveOptions.OutputFormat != "" {
		params.OutputFormat = sdkopenai.ImageGenerateParamsOutputFormat(imageOutputFormat(effectiveOptions.OutputFormat))
	}
	if effectiveOptions.Width != nil && effectiveOptions.Height != nil {
		params.Size = sdkopenai.ImageGenerateParamsSize(fmt.Sprintf("%dx%d", *effectiveOptions.Width, *effectiveOptions.Height))
	}

	return params, nil
}

type imageResponse struct {
	Created      int64                                 `json:"created"`
	OutputFormat *sdkopenai.ImagesResponseOutputFormat `json:"output_format"`
	Data         []generatedImage                      `json:"data"`
}

type generatedImage struct {
	URL           string `json:"url"`
	Data          []byte `json:"b64_json"`
	RevisedPrompt string `json:"revised_prompt"`
}

func (g generatedImage) media(mimeType string) (*media.Media, error) {
	switch {
	case g.URL != "" && len(g.Data) == 0:
		return media.NewURI(mimeType, g.URL)
	case g.URL == "" && len(g.Data) > 0:
		return media.NewBytes(mimeType, g.Data)
	default:
		return nil, errors.New("response must contain exactly one of URL or base64 payload")
	}
}

func (i *ImageModel) buildImageResponse(resp *imageResponse, requestedFormat sdkopenai.ImageGenerateParamsOutputFormat) (*image.Response, error) {
	if len(resp.Data) == 0 {
		return nil, fmt.Errorf("%w: openai: image response has no data", image.ErrInvalidResponse)
	}
	format := cmp.Or(sdkopenai.ImagesResponseOutputFormat(requestedFormat), sdkopenai.ImagesResponseOutputFormatPNG)
	if resp.OutputFormat != nil {
		format = *resp.OutputFormat
	}
	mimeType := string(imageOutputType(format))

	outputs := make([]*image.Output, 0, len(resp.Data))
	for index, generated := range resp.Data {
		value, err := generated.media(mimeType)
		if err != nil {
			return nil, fmt.Errorf("%w: openai: image %d: %w", image.ErrInvalidResponse, index, err)
		}
		var outputMetadata metadata.Map
		if generated.RevisedPrompt != "" {
			if setErr := outputMetadata.Set(i.provider+ImageRevisedPromptMetadataSuffix, generated.RevisedPrompt); setErr != nil {
				return nil, setErr
			}
		}
		output, err := image.NewOutput(value, outputMetadata)
		if err != nil {
			return nil, err
		}
		outputs = append(outputs, output)
	}

	responseMetadata := &image.ResponseMetadata{}
	if resp.Created > 0 {
		responseMetadata.CreatedAt = time.Unix(resp.Created, 0).UTC()
	}
	return image.NewResponse(outputs, responseMetadata)
}

// OpenAI names this format svg. Its other format names are image subtypes.
const imageSVGSubtype = "svg+xml"

func imageOutputType(format sdkopenai.ImagesResponseOutputFormat) media.Type {
	if format == sdkopenai.ImagesResponseOutputFormatSvg {
		return media.TopLevelImage.Type(imageSVGSubtype)
	}
	return media.TopLevelImage.Type(string(format))
}

func imageOutputFormat(mediaType media.Type) sdkopenai.ImagesResponseOutputFormat {
	if mediaType.Subtype() == imageSVGSubtype {
		return sdkopenai.ImagesResponseOutputFormatSvg
	}
	return sdkopenai.ImagesResponseOutputFormat(mediaType.Subtype())
}

func (i *ImageModel) Call(ctx context.Context, req *image.Request) (*image.Response, error) {
	apiReq, err := i.buildAPIImageRequest(req)
	if err != nil {
		return nil, &invocation.Failure{Kind: invocation.FailureNotExecuted, Cause: err}
	}

	apiResp, err := i.api.image(ctx, *apiReq)
	if err != nil {
		return nil, invocation.FailureOf(err)
	}

	return i.buildImageResponse(apiResp, apiReq.OutputFormat)
}
