package protocol

const GoogleProvider = "google"

const DefaultBaseURL = "https://generativelanguage.googleapis.com"

const (
	RequestExtensionSuffix               = "/request"
	ResponseExtensionSuffix              = "/response"
	SpeechRequestExtensionSuffix         = "/speech_request"
	SpeechResponseExtensionSuffix        = "/speech_response"
	TranscriptionRequestExtensionSuffix  = "/transcription_request"
	TranscriptionResponseExtensionSuffix = "/transcription_response"
	EmbeddingRequestExtensionSuffix      = "/embedding_request"
	ImageRequestExtensionSuffix          = "/image_request"
	ImageResponseExtensionSuffix         = "/image_response"
)

const (
	SpeechRequestExtensionKey         = GoogleProvider + SpeechRequestExtensionSuffix
	SpeechResponseExtensionKey        = GoogleProvider + SpeechResponseExtensionSuffix
	TranscriptionRequestExtensionKey  = GoogleProvider + TranscriptionRequestExtensionSuffix
	TranscriptionResponseExtensionKey = GoogleProvider + TranscriptionResponseExtensionSuffix
	EmbeddingRequestExtensionKey      = GoogleProvider + EmbeddingRequestExtensionSuffix
)

const (
	partReplayStateMetadataSuffix                 = "/part_state"
	embeddingTokenCountMetadataSuffix             = "/token_count"
	embeddingTruncatedMetadataSuffix              = "/truncated"
	embeddingBillableCharacterCountMetadataSuffix = "/billable_character_count"
)

const (
	ModelGemini4Carbon     = "gemini-4-carbon"
	ModelGemini4Neon       = "gemini-4-neon"
	ModelGeminiHelium      = "gemini-helium"
	ModelGemini38Flash     = "gemini-3.8-flash"
	ModelGemini36Flash     = "gemini-3.6-flash"
	ModelGemini35FlashLite = "gemini-3.5-flash-lite"

	ModelGemini25FlashPreviewTTS = "gemini-2.5-flash-preview-tts"
	ModelGemini25ProPreviewTTS   = "gemini-2.5-pro-preview-tts"
	ModelGemini31FlashTTSPreview = "gemini-3.1-flash-tts-preview"

	ModelGeminiNanoBanana3      = "gemini-nano-banana-3"
	ModelGeminiNanoBanana21     = "gemini-nano-banana-2.1"
	ModelGemini3ProImage        = "gemini-3-pro-image"
	ModelGemini31FlashLiteImage = "gemini-3.1-flash-lite-image"

	ModelGeminiEmbedding2 = "gemini-embedding-2"
)
