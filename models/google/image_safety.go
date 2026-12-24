package google

type ImageSafetySetting struct {
	Type      ImageSafetyCategory  `json:"type"`
	Threshold ImageSafetyThreshold `json:"threshold"`
	Method    ImageSafetyMethod    `json:"method,omitempty"`
}

type ImageSafetyCategory string

const (
	ImageSafetyCategoryHateSpeech            ImageSafetyCategory = "hate_speech"
	ImageSafetyCategoryDangerousContent      ImageSafetyCategory = "dangerous_content"
	ImageSafetyCategoryHarassment            ImageSafetyCategory = "harassment"
	ImageSafetyCategorySexuallyExplicit      ImageSafetyCategory = "sexually_explicit"
	ImageSafetyCategoryImageHate             ImageSafetyCategory = "image_hate"
	ImageSafetyCategoryImageDangerousContent ImageSafetyCategory = "image_dangerous_content"
	ImageSafetyCategoryImageHarassment       ImageSafetyCategory = "image_harassment"
	ImageSafetyCategoryImageSexuallyExplicit ImageSafetyCategory = "image_sexually_explicit"
	ImageSafetyCategoryJailbreak             ImageSafetyCategory = "jailbreak"
)

type ImageSafetyThreshold string

const (
	ImageSafetyThresholdBlockLowAndAbove    ImageSafetyThreshold = "block_low_and_above"
	ImageSafetyThresholdBlockMediumAndAbove ImageSafetyThreshold = "block_medium_and_above"
	ImageSafetyThresholdBlockOnlyHigh       ImageSafetyThreshold = "block_only_high"
	ImageSafetyThresholdBlockNone           ImageSafetyThreshold = "block_none"
	ImageSafetyThresholdOff                 ImageSafetyThreshold = "off"
)

type ImageSafetyMethod string

const (
	ImageSafetyMethodSeverity    ImageSafetyMethod = "severity"
	ImageSafetyMethodProbability ImageSafetyMethod = "probability"
)
