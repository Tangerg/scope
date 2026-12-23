package openai

// The key of a request extension is the provider followed by the suffix of its
// modality.
const (
	Provider = "openai"

	SpeechRequestExtensionSuffix        = "/speech_request"
	TranscriptionRequestExtensionSuffix = "/transcription_request"
	TranslationRequestExtensionSuffix   = "/translation_request"
	EmbeddingRequestExtensionSuffix     = "/embedding_request"
	ImageRequestExtensionSuffix         = "/image_request"
	ModerationRequestExtensionSuffix    = "/moderation_request"
	// ImageRevisedPromptMetadataSuffix ends the metadata key of the prompt that
	// the provider used instead of the one in the request.
	ImageRevisedPromptMetadataSuffix = "/revised_prompt"

	SpeechRequestExtensionKey        = Provider + SpeechRequestExtensionSuffix
	TranscriptionRequestExtensionKey = Provider + TranscriptionRequestExtensionSuffix
	TranslationRequestExtensionKey   = Provider + TranslationRequestExtensionSuffix
	EmbeddingRequestExtensionKey     = Provider + EmbeddingRequestExtensionSuffix
	ImageRequestExtensionKey         = Provider + ImageRequestExtensionSuffix
	ModerationRequestExtensionKey    = Provider + ModerationRequestExtensionSuffix
)
