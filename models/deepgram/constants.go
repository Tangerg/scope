package deepgram

const (
	Provider = "deepgram"
)

const (
	SpeechRequestExtensionKey         = Provider + "/speech_request"
	SpeechResponseExtensionKey        = Provider + "/speech_response"
	TranscriptionRequestExtensionKey  = Provider + "/transcription_request"
	TranscriptionResponseExtensionKey = Provider + "/transcription_response"

	DefaultBaseURL = "https://api.deepgram.com/v1"
)
