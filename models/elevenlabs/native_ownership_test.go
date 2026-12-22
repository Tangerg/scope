package elevenlabs_test

import (
	jsonv2 "encoding/json/v2"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/Tangerg/scope/core/media"
	"github.com/Tangerg/scope/core/metadata"
	"github.com/Tangerg/scope/core/speech"
	"github.com/Tangerg/scope/core/transcription"
	"github.com/Tangerg/scope/models/elevenlabs"
)

func TestTranscriptionRejectsNativeCoreFieldsBeforeIO(t *testing.T) {
	for _, field := range []string{"model_id", "language_code"} {
		for _, defaults := range []bool{false, true} {
			t.Run(field+map[bool]string{false: "/request", true: "/defaults"}[defaults], func(t *testing.T) {
				requests := 0
				server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
					requests++
					writer.WriteHeader(http.StatusBadRequest)
				}))
				defer server.Close()
				var extensions metadata.Extensions
				if err := extensions.Set(elevenlabs.TranscriptionRequestExtensionKey, map[string]any{field: nil}); err != nil {
					t.Fatal(err)
				}
				options := transcription.Options{Model: "test-model"}
				audio, err := media.NewBytes("audio/mpeg", []byte("audio"))
				if err != nil {
					t.Fatal(err)
				}
				request, err := transcription.NewRequest(audio)
				if err != nil {
					t.Fatal(err)
				}
				if defaults {
					options.Extensions = extensions
				} else {
					request.Options.Extensions = extensions
				}
				model, err := elevenlabs.NewTranscriptionModel(t.Context(), elevenlabs.TranscriptionModelConfig{APIKey: "test", BaseURL: server.URL, DefaultOptions: options})
				if defaults {
					if !errors.Is(err, jsonv2.ErrUnknownName) {
						t.Fatalf("construction error = %v", err)
					}
					return
				}
				if err != nil {
					t.Fatal(err)
				}
				_, err = model.Call(t.Context(), request)
				if err == nil || !errors.Is(err, jsonv2.ErrUnknownName) || requests != 0 {
					t.Fatalf("native field accepted: requests=%d error=%v", requests, err)
				}
			})
		}
	}
}

func TestSpeechRejectsNativeCoreFieldsBeforeIO(t *testing.T) {
	for name, extension := range map[string]any{
		"text":   map[string]any{"text": "other"},
		"model":  map[string]any{"model_id": "other"},
		"voice":  map[string]any{"voice_id": "other"},
		"format": map[string]any{"output_format": "mp3_44100_128"},
		"speed":  map[string]any{"voice_settings": map[string]any{"speed": 0.8}},
	} {
		t.Run(name, func(t *testing.T) {
			calls := 0
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { calls++; w.WriteHeader(http.StatusBadRequest) }))
			defer server.Close()
			opts := speech.Options{Model: "eleven_multilingual_v2", Voice: "voice-1"}
			if err := opts.Extensions.Set(elevenlabs.SpeechRequestExtensionKey, extension); err != nil {
				t.Fatal(err)
			}
			model, err := elevenlabs.NewSpeechModel(t.Context(), elevenlabs.SpeechModelConfig{APIKey: "test", BaseURL: server.URL, DefaultOptions: opts})
			if model != nil || !errors.Is(err, jsonv2.ErrUnknownName) || calls != 0 {
				t.Fatalf("calls=%d error=%v", calls, err)
			}
		})
	}
}
