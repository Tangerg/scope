package hume

// Provider is the stable backend name for host-side attribution.
const (
	Provider = "hume"
)

const (
	SpeechRequestExtensionKey = Provider + "/speech_request"
	// SpeechResponseExtensionKey preserves the native response, or the current
	// stream event, without the audio its output carries.
	SpeechResponseExtensionKey = Provider + "/speech_response"
	DefaultBaseURL             = "https://api.hume.ai/v0"
)

const (
	ModelOctave1 = "1"
	ModelOctave2 = "2"
)
