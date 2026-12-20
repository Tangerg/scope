package deepgram

import (
	"math"
	"strconv"
	"testing"

	"github.com/Tangerg/scope/core/speech"
	"github.com/Tangerg/scope/core/transcription"
	"github.com/Tangerg/scope/httpguard"
)

func TestAPIResponseLimit(t *testing.T) {
	for _, test := range []struct {
		name   string
		limit  int64
		reject bool
	}{
		{name: "default"},
		{name: "explicit", limit: 64},
		{name: "negative", limit: -1, reject: true},
		{name: "largest 32 bit limit", limit: math.MaxInt32},
		{name: "above 32 bit limit", limit: math.MaxInt32 + 1, reject: strconv.IntSize == 32},
	} {
		t.Run(test.name, func(t *testing.T) {
			tts := SpeechModelConfig{
				APIKey:           "test-key",
				DefaultOptions:   speech.Options{Model: "aura-asteria-en"},
				MaxResponseBytes: speech.AudioByteLimit(test.limit),
			}
			stt := TranscriptionModelConfig{
				APIKey:           "test-key",
				DefaultOptions:   transcription.Options{Model: "nova-3"},
				MaxResponseBytes: test.limit,
			}
			speaker, speakErr := NewSpeechModel(t.Context(), tts)
			listener, listenErr := NewTranscriptionModel(t.Context(), stt)
			for operation, err := range map[string]error{
				"validate speech":         tts.Validate(),
				"construct speech":        speakErr,
				"validate transcription":  stt.Validate(),
				"construct transcription": listenErr,
			} {
				if (err != nil) != test.reject {
					t.Fatalf("%s: limit=%d, reject=%t, err=%v", operation, test.limit, test.reject, err)
				}
			}
			if test.reject {
				if speaker != nil || listener != nil {
					t.Fatal("rejected limit produced a model")
				}
				return
			}
			audio, body := test.limit, test.limit
			if test.limit == 0 {
				audio = speech.DefaultMaxAudioBytes
				body = httpguard.DefaultMaxJSONResponseBytes
			}
			if speaker.maxAudioBytes != audio || int64(listener.api.http.ResponseBodyLimit) != body {
				t.Fatalf("audio=%d body=%d, want %d and %d", speaker.maxAudioBytes, listener.api.http.ResponseBodyLimit, audio, body)
			}
		})
	}
}
