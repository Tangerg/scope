package vertexai

import "github.com/Tangerg/scope/models/google/internal/protocol"

const (
	Provider = "vertexai"

	RequestExtensionKey               = Provider + protocol.RequestExtensionSuffix
	ResponseExtensionKey              = Provider + protocol.ResponseExtensionSuffix
	SpeechRequestExtensionKey         = Provider + protocol.SpeechRequestExtensionSuffix
	SpeechResponseExtensionKey        = Provider + protocol.SpeechResponseExtensionSuffix
	TranscriptionRequestExtensionKey  = Provider + protocol.TranscriptionRequestExtensionSuffix
	TranscriptionResponseExtensionKey = Provider + protocol.TranscriptionResponseExtensionSuffix
	// EmbeddingRequestExtensionKey holds the fields of genai.EmbedContentConfig
	// except outputDimensionality and httpOptions.
	EmbeddingRequestExtensionKey = Provider + protocol.EmbeddingRequestExtensionSuffix
	ImageRequestExtensionKey     = Provider + protocol.ImageRequestExtensionSuffix
	ImageResponseExtensionKey    = Provider + protocol.ImageResponseExtensionSuffix

	ModelGeminiNanoBanana3 = protocol.ModelGeminiNanoBanana3
	ModelGemini3ProImage   = protocol.ModelGemini3ProImage
)

// See https://cloud.google.com/vertex-ai/generative-ai/docs/learn/locations for
// all locations.
const (
	LocationUSCentral1 = "us-central1"

	LocationGlobal = "global"

	LocationEuropeWest4 = "europe-west4"

	LocationAsiaSoutheast1 = "asia-southeast1"

	LocationAsiaNortheast1 = "asia-northeast1"
)
