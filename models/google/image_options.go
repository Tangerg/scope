package google

import "github.com/Tangerg/scope/core/media"

// ImageGenerationOptions holds request fields of the Interactions API that Core
// does not have. It goes under [ImageRequestExtensionKey].
type ImageGenerationOptions struct {
	AspectRatio           ImageAspectRatio          `json:"aspect_ratio,omitempty"`
	ImageSize             ImageSize                 `json:"image_size,omitempty"`
	Background            ImageBackground           `json:"background,omitempty"`
	Delivery              ImageDelivery             `json:"delivery,omitempty"`
	PreviousInteractionID string                    `json:"previous_interaction_id,omitempty"`
	Store                 *bool                     `json:"store,omitzero"`
	ThinkingLevel         ImageThinkingLevel        `json:"thinking_level,omitempty"`
	ThinkingSummaries     ImageThinkingSummaryMode  `json:"thinking_summaries,omitempty"`
	ServiceTier           ImageServiceTier          `json:"service_tier,omitempty"`
	Labels                map[string]string         `json:"labels,omitempty"`
	InputImages           []*media.Media            `json:"input_images,omitempty"`
	GoogleSearch          *ImageGoogleSearchOptions `json:"google_search,omitzero"`
	SafetySettings        []ImageSafetySetting      `json:"safety_settings,omitempty"`
}

type ImageGoogleSearchOptions struct {
	SearchTypes []ImageSearchType `json:"search_types,omitempty"`
}

type ImageAspectRatio string

const (
	ImageAspectRatio1x1  ImageAspectRatio = "1:1"
	ImageAspectRatio2x3  ImageAspectRatio = "2:3"
	ImageAspectRatio3x2  ImageAspectRatio = "3:2"
	ImageAspectRatio3x4  ImageAspectRatio = "3:4"
	ImageAspectRatio4x3  ImageAspectRatio = "4:3"
	ImageAspectRatio4x5  ImageAspectRatio = "4:5"
	ImageAspectRatio5x4  ImageAspectRatio = "5:4"
	ImageAspectRatio9x16 ImageAspectRatio = "9:16"
	ImageAspectRatio16x9 ImageAspectRatio = "16:9"
	ImageAspectRatio21x9 ImageAspectRatio = "21:9"
	ImageAspectRatio1x8  ImageAspectRatio = "1:8"
	ImageAspectRatio8x1  ImageAspectRatio = "8:1"
	ImageAspectRatio1x4  ImageAspectRatio = "1:4"
	ImageAspectRatio4x1  ImageAspectRatio = "4:1"
)

type ImageSize string

const (
	ImageSize512 ImageSize = "512"
	ImageSize1K  ImageSize = "1K"
	ImageSize2K  ImageSize = "2K"
	ImageSize4K  ImageSize = "4K"
	ImageSize8K  ImageSize = "8K"
)

type ImageBackground string

const (
	ImageBackgroundAuto        ImageBackground = "auto"
	ImageBackgroundTransparent ImageBackground = "transparent"
	ImageBackgroundOpaque      ImageBackground = "opaque"
)

type ImageDelivery string

const (
	ImageDeliveryInline ImageDelivery = "inline"
	ImageDeliveryURI    ImageDelivery = "uri"
)

type ImageThinkingLevel string

const (
	ImageThinkingLevelMinimal ImageThinkingLevel = "minimal"
	ImageThinkingLevelLow     ImageThinkingLevel = "low"
	ImageThinkingLevelMedium  ImageThinkingLevel = "medium"
	ImageThinkingLevelHigh    ImageThinkingLevel = "high"
)

type ImageThinkingSummaryMode string

const (
	ImageThinkingSummaryModeAuto ImageThinkingSummaryMode = "auto"
	ImageThinkingSummaryModeNone ImageThinkingSummaryMode = "none"
)

type ImageServiceTier string

const (
	ImageServiceTierFlex     ImageServiceTier = "flex"
	ImageServiceTierStandard ImageServiceTier = "standard"
	ImageServiceTierPriority ImageServiceTier = "priority"
)

type ImageSearchType string

const (
	ImageSearchTypeWeb   ImageSearchType = "web_search"
	ImageSearchTypeImage ImageSearchType = "image_search"
)
