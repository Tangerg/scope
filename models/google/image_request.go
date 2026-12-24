package google

import (
	"errors"
	"fmt"
	"slices"

	"github.com/Tangerg/scope/core/image"
	"github.com/Tangerg/scope/core/media"
)

const (
	imageInteractionType             = "image"
	imageInteractionTextType         = "text"
	imageInteractionGoogleSearchType = "google_search"
)

type imageInteractionRequest struct {
	Model                 string                            `json:"model"`
	Input                 any                               `json:"input"`
	Tools                 []imageInteractionTool            `json:"tools,omitempty"`
	ResponseFormat        imageInteractionResponseFormat    `json:"response_format"`
	Store                 *bool                             `json:"store,omitzero"`
	GenerationConfig      *imageInteractionGenerationConfig `json:"generation_config,omitzero"`
	PreviousInteractionID string                            `json:"previous_interaction_id,omitempty"`
	Labels                map[string]string                 `json:"labels,omitempty"`
	SafetySettings        []ImageSafetySetting              `json:"safety_settings,omitempty"`
	ServiceTier           ImageServiceTier                  `json:"service_tier,omitempty"`
}

type imageInteractionContent struct {
	Type     string `json:"type"`
	Text     string `json:"text,omitempty"`
	Data     []byte `json:"data,omitempty"`
	URI      string `json:"uri,omitempty"`
	MIMEType string `json:"mime_type,omitempty"`
}

type imageInteractionTool struct {
	Type        string            `json:"type"`
	SearchTypes []ImageSearchType `json:"search_types,omitempty"`
}

type imageInteractionResponseFormat struct {
	Type        string           `json:"type"`
	MIMEType    string           `json:"mime_type,omitempty"`
	AspectRatio ImageAspectRatio `json:"aspect_ratio,omitempty"`
	ImageSize   ImageSize        `json:"image_size,omitempty"`
	Background  ImageBackground  `json:"background,omitempty"`
	Delivery    ImageDelivery    `json:"delivery,omitempty"`
}

type imageInteractionGenerationConfig struct {
	Seed              *int64                   `json:"seed,omitzero"`
	ThinkingLevel     ImageThinkingLevel       `json:"thinking_level,omitempty"`
	ThinkingSummaries ImageThinkingSummaryMode `json:"thinking_summaries,omitempty"`
}

func newImageInteractionRequest(req *image.Request, defaults image.Options) (*imageInteractionRequest, error) {
	req, err := req.Resolve(defaults)
	if err != nil {
		return nil, err
	}
	providerOpts, err := admitImageOptions(req.Options)
	if err != nil {
		return nil, err
	}

	responseFormat := imageInteractionResponseFormat{
		Type:        imageInteractionType,
		MIMEType:    string(req.Options.OutputFormat),
		AspectRatio: providerOpts.AspectRatio,
		ImageSize:   providerOpts.ImageSize,
		Background:  providerOpts.Background,
		Delivery:    providerOpts.Delivery,
	}
	generationConfig := &imageInteractionGenerationConfig{
		Seed:              req.Options.Seed,
		ThinkingLevel:     providerOpts.ThinkingLevel,
		ThinkingSummaries: providerOpts.ThinkingSummaries,
	}
	if *generationConfig == (imageInteractionGenerationConfig{}) {
		generationConfig = nil
	}

	input := any(req.Prompt)
	if len(providerOpts.InputImages) > 0 {
		contents := make([]imageInteractionContent, 0, len(providerOpts.InputImages)+1)
		contents = append(contents, imageInteractionContent{Type: imageInteractionTextType, Text: req.Prompt})
		for index, value := range providerOpts.InputImages {
			content, err := imageInteractionContentFromMedia(value)
			if err != nil {
				return nil, fmt.Errorf("google: image: input_images[%d]: %w", index, err)
			}
			contents = append(contents, content)
		}
		input = contents
	}

	apiReq := &imageInteractionRequest{
		Model:                 req.Options.Model,
		Input:                 input,
		ResponseFormat:        responseFormat,
		Store:                 providerOpts.Store,
		GenerationConfig:      generationConfig,
		PreviousInteractionID: providerOpts.PreviousInteractionID,
		Labels:                providerOpts.Labels,
		SafetySettings:        providerOpts.SafetySettings,
		ServiceTier:           providerOpts.ServiceTier,
	}
	if providerOpts.GoogleSearch != nil {
		apiReq.Tools = []imageInteractionTool{{
			Type:        imageInteractionGoogleSearchType,
			SearchTypes: slices.Clone(providerOpts.GoogleSearch.SearchTypes),
		}}
	}
	return apiReq, nil
}

func admitImageOptions(options image.Options) (*ImageGenerationOptions, error) {
	switch {
	case options.Height != nil:
		return nil, errors.New("google: image: height is not supported")
	case options.NegativePrompt != "":
		return nil, errors.New("google: image: negative_prompt is not supported")
	case options.Width != nil:
		return nil, errors.New("google: image: width is not supported")
	}
	providerOpts, _, err := options.Extensions.Decode[ImageGenerationOptions](ImageRequestExtensionKey)
	if err != nil {
		return nil, err
	}
	for index, value := range providerOpts.InputImages {
		if _, err := imageInteractionContentFromMedia(value); err != nil {
			return nil, fmt.Errorf("google: image: input_images[%d]: %w", index, err)
		}
	}
	return &providerOpts, nil
}

func imageInteractionContentFromMedia(value *media.Media) (imageInteractionContent, error) {
	if err := value.RequireMIME(); err != nil {
		return imageInteractionContent{}, err
	}
	mediaType := value.Type()
	if mediaType.TopLevel() != media.TopLevelImage {
		return imageInteractionContent{}, fmt.Errorf("MIME type %q is not an image", value.MIME)
	}
	content := imageInteractionContent{Type: imageInteractionType, MIMEType: string(mediaType)}
	switch value.Source.Kind {
	case media.SourceBytes:
		content.Data = value.Source.Bytes
	case media.SourceURI:
		content.URI = value.Source.URI
	default:
		return imageInteractionContent{}, fmt.Errorf("source kind %q is not supported by the Interactions API", value.Source.Kind)
	}
	return content, nil
}
