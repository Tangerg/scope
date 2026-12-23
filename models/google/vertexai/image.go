package vertexai

import (
	"context"
	"errors"
	"fmt"
	"math"

	"google.golang.org/genai"

	"github.com/Tangerg/scope/core/image"
	"github.com/Tangerg/scope/core/invocation"
	"github.com/Tangerg/scope/core/media"
	"github.com/Tangerg/scope/core/metadata"
	"github.com/Tangerg/scope/models/google/internal/protocol"
)

type ImageModelConfig struct {
	Client         ClientConfig
	DefaultOptions image.Options
}

func (i ImageModelConfig) Validate() error {
	if err := i.Client.validateOptions(i.DefaultOptions); err != nil {
		return err
	}
	_, err := admitImageOptions(i.DefaultOptions)
	return err
}

const (
	vertexAPIVersion = "v1"
	mediaTypePNG     = "image/png"
	mediaTypeJPEG    = "image/jpeg"
)

// The Imagen enum genai.PersonGeneration of the SDK has another spelling of
// ALLOW_NONE.
type ImagePersonGeneration string

const (
	ImagePersonGenerationUnspecified ImagePersonGeneration = "PERSON_GENERATION_UNSPECIFIED"
	ImagePersonGenerationAllowAll    ImagePersonGeneration = "ALLOW_ALL"
	ImagePersonGenerationAllowAdult  ImagePersonGeneration = "ALLOW_ADULT"
	ImagePersonGenerationAllowNone   ImagePersonGeneration = "ALLOW_NONE"
)

func (i ImagePersonGeneration) validate() error {
	switch i {
	case "", ImagePersonGenerationUnspecified, ImagePersonGenerationAllowAll, ImagePersonGenerationAllowAdult, ImagePersonGenerationAllowNone:
		return nil
	default:
		return fmt.Errorf("vertexai: image: unsupported person_generation %q", i)
	}
}

// ImageGenerationOptions holds the request fields of image generation that Core
// does not have. It goes under [ImageRequestExtensionKey]. InputImages are the
// images to edit.
type ImageGenerationOptions struct {
	InputImages              []*media.Media        `json:"input_images,omitempty"`
	AspectRatio              string                `json:"aspect_ratio,omitempty"`
	ImageSize                string                `json:"image_size,omitempty"`
	PersonGeneration         ImagePersonGeneration `json:"person_generation,omitempty"`
	ProminentPeople          genai.ProminentPeople `json:"prominent_people,omitempty"`
	OutputCompressionQuality *int32                `json:"output_compression_quality,omitzero"`
}

func (i ImageGenerationOptions) validate() error {
	if err := i.PersonGeneration.validate(); err != nil {
		return err
	}
	switch i.ProminentPeople {
	case "", genai.ProminentPeopleUnspecified, genai.ProminentPeopleAllowProminentPeople, genai.ProminentPeopleBlockProminentPeople:
		return nil
	default:
		return fmt.Errorf("vertexai: image: unsupported prominent_people %q", i.ProminentPeople)
	}
}

var _ image.Model = (*ImageModel)(nil)

// ImageModel generates images with the Gemini models that do so in
// GenerateContent, not with Imagen. A width, a height, or a negative prompt is
// an error.
type ImageModel struct {
	client         *protocol.GenerationClient
	defaultOptions image.Options
}

func NewImageModel(ctx context.Context, config ImageModelConfig) (*ImageModel, error) {
	if err := config.Validate(); err != nil {
		return nil, err
	}
	clientConfig := config.Client.protocol()
	clientConfig.APIVersion = vertexAPIVersion
	client, err := protocol.NewGenerationClient(ctx, clientConfig, image.ErrInvalidResponse)
	if err != nil {
		return nil, fmt.Errorf("vertexai: create Gen AI client: %w", err)
	}
	return &ImageModel{client: client, defaultOptions: config.DefaultOptions.Clone()}, nil
}

func (i *ImageModel) buildRequest(req *image.Request) (string, []*genai.Content, *genai.GenerateContentConfig, error) {
	req, err := req.Resolve(i.defaultOptions)
	if err != nil {
		return "", nil, nil, err
	}
	providerOpts, err := admitImageOptions(req.Options)
	if err != nil {
		return "", nil, nil, err
	}
	config := genai.GenerateContentConfig{
		ResponseModalities: []string{string(genai.ModalityImage)},
		ImageConfig: &genai.ImageConfig{
			AspectRatio:              providerOpts.AspectRatio,
			ImageSize:                providerOpts.ImageSize,
			PersonGeneration:         string(providerOpts.PersonGeneration),
			ProminentPeople:          providerOpts.ProminentPeople,
			OutputCompressionQuality: providerOpts.OutputCompressionQuality,
		},
	}
	if req.Options.Seed != nil {
		config.Seed = new(int32(*req.Options.Seed))
	}
	if req.Options.OutputFormat != "" {
		config.ImageConfig.OutputMIMEType = string(req.Options.OutputFormat)
	}

	parts := make([]*genai.Part, 0, len(providerOpts.InputImages)+1)
	parts = append(parts, genai.NewPartFromText(req.Prompt))
	for index, value := range providerOpts.InputImages {
		part, err := vertexImagePart(value)
		if err != nil {
			return "", nil, nil, fmt.Errorf("vertexai: image: input_images[%d]: %w", index, err)
		}
		parts = append(parts, part)
	}
	contents := []*genai.Content{genai.NewContentFromParts(parts, genai.RoleUser)}
	return req.Options.Model, contents, &config, nil
}

func admitImageOptions(options image.Options) (*ImageGenerationOptions, error) {
	switch {
	case options.Height != nil:
		return nil, errors.New("vertexai: image: height is not supported")
	case options.NegativePrompt != "":
		return nil, errors.New("vertexai: image: negative_prompt is not supported")
	case options.Width != nil:
		return nil, errors.New("vertexai: image: width is not supported")
	case options.Seed != nil && *options.Seed > math.MaxInt32:
		return nil, fmt.Errorf("vertexai: image: seed exceeds int32: %d", *options.Seed)
	case options.OutputFormat != "" && options.OutputFormat != mediaTypePNG && options.OutputFormat != mediaTypeJPEG:
		return nil, fmt.Errorf("vertexai: image: unsupported output format %q; use %s or %s",
			options.OutputFormat, mediaTypePNG, mediaTypeJPEG)
	}
	providerOpts, _, err := options.Extensions.Decode[ImageGenerationOptions](ImageRequestExtensionKey)
	if err != nil {
		return nil, err
	}
	if err := providerOpts.validate(); err != nil {
		return nil, err
	}
	for index, value := range providerOpts.InputImages {
		if _, err := vertexImagePart(value); err != nil {
			return nil, fmt.Errorf("vertexai: image: input_images[%d]: %w", index, err)
		}
	}
	return &providerOpts, nil
}

func vertexImagePart(value *media.Media) (*genai.Part, error) {
	if err := value.Validate(); err != nil {
		return nil, err
	}
	mediaType := value.Type()
	if mediaType.TopLevel() != media.TopLevelImage {
		return nil, fmt.Errorf("MIME type %q is not an image", value.MIME)
	}
	switch value.Source.Kind {
	case media.SourceBytes:
		return genai.NewPartFromBytes(value.Source.Bytes, string(mediaType)), nil
	case media.SourceURI:
		return genai.NewPartFromURI(value.Source.URI, string(mediaType)), nil
	default:
		return nil, fmt.Errorf("source kind %q is not supported by Vertex GenerateContent", value.Source.Kind)
	}
}

func declaresImage(declaration string) bool {
	mediaType, err := media.ParseType(declaration)
	return err == nil && mediaType.TopLevel() == media.TopLevelImage
}

func (i *ImageModel) buildResponse(apiResp *genai.GenerateContentResponse) (*image.Response, error) {
	if apiResp == nil {
		return nil, errors.New("vertexai: image: nil GenerateContent response")
	}
	if err := protocol.ValidateGenerationCompletion(apiResp); err != nil {
		return nil, fmt.Errorf("%w: vertexai: image: %w", image.ErrInvalidResponse, err)
	}
	var outputs []*image.Output
	for candidateIndex, candidate := range apiResp.Candidates {
		if candidate == nil || candidate.Content == nil {
			continue
		}
		for partIndex, part := range candidate.Content.Parts {
			if part == nil || part.Thought {
				continue
			}
			var value *media.Media
			var err error
			switch {
			case part.InlineData != nil && declaresImage(part.InlineData.MIMEType):
				value, err = media.NewBytes(part.InlineData.MIMEType, part.InlineData.Data)
			case part.FileData != nil && declaresImage(part.FileData.MIMEType):
				value, err = media.NewURI(part.FileData.MIMEType, part.FileData.FileURI)
			default:
				continue
			}
			if err != nil {
				return nil, fmt.Errorf("%w: vertexai: image: candidates[%d].parts[%d]: %w", image.ErrInvalidResponse, candidateIndex, partIndex, err)
			}
			output, err := image.NewOutput(value, metadata.Map{})
			if err != nil {
				return nil, err
			}
			outputs = append(outputs, output)
		}
	}
	if len(outputs) == 0 {
		return nil, fmt.Errorf("%w: vertexai: image: response has no final image parts", image.ErrInvalidResponse)
	}

	meta := &image.ResponseMetadata{}
	if !apiResp.CreateTime.IsZero() {
		meta.CreatedAt = apiResp.CreateTime.UTC()
	}
	if err := protocol.PreserveNativeResponse(&meta.Extra, ImageResponseExtensionKey, apiResp); err != nil {
		return nil, err
	}
	return image.NewResponse(outputs, meta)
}

func (i *ImageModel) Call(ctx context.Context, req *image.Request) (*image.Response, error) {
	if i == nil || i.client == nil {
		return nil, &invocation.Failure{Kind: invocation.FailureNotExecuted, Cause: errors.New("vertexai: image: nil model")}
	}
	modelName, contents, config, err := i.buildRequest(req)
	if err != nil {
		return nil, &invocation.Failure{Kind: invocation.FailureNotExecuted, Cause: err}
	}
	apiResp, err := i.client.GenerateContent(ctx, modelName, contents, config)
	if err != nil {
		return nil, fmt.Errorf("vertexai: image: GenerateContent: %w", err)
	}
	return i.buildResponse(apiResp)
}
