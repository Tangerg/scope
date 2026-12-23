package hume

const (
	Provider = "hume"
)

const (
	SpeechRequestExtensionKey = Provider + "/speech_request"
	// SpeechResponseExtensionKey holds the response, or the event of a stream,
	// without the audio.
	SpeechResponseExtensionKey = Provider + "/speech_response"
	DefaultBaseURL             = "https://api.hume.ai/v0"
)

const (
	ModelOctave1 = "1"
	ModelOctave2 = "2"
)
