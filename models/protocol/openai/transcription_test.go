package openai_test

import (
	"io"
	"net/http"
	"testing"

	"github.com/Tangerg/scope/core/media"
	"github.com/Tangerg/scope/core/modeltest"
	"github.com/Tangerg/scope/core/transcription"
	openaiprotocol "github.com/Tangerg/scope/models/protocol/openai"
)

func TestAudioTextModels_Call_Mock(t *testing.T) {
	opts := transcription.Options{Model: "whisper-1"}
	err := opts.Validate()
	if err != nil {
		t.Fatal(err)
	}
	tests := []struct {
		name     string
		response string
		want     string
		newModel func(string) (transcription.Model, error)
	}{
		{
			name:     "transcription",
			response: `{"text":"hello world"}`,
			want:     "hello world",
			newModel: func(baseURL string) (transcription.Model, error) {
				return openaiprotocol.NewTranscriptionModel(t.Context(), openaiprotocol.TranscriptionModelConfig{
					Provider: "openai", APIKey: "test-key", DefaultOptions: opts, BaseURL: baseURL,
				})
			},
		},
		{
			name:     "translation",
			response: `{"text":"good morning"}`,
			want:     "good morning",
			newModel: func(baseURL string) (transcription.Model, error) {
				return openaiprotocol.NewAudioTranslationModel(t.Context(), openaiprotocol.AudioTranslationModelConfig{
					Provider: "openai", APIKey: "test-key", DefaultOptions: opts, BaseURL: baseURL,
				})
			},
		},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			srv := modeltest.JSONServer(http.StatusOK, test.response, func(wire *http.Request) {
				path := "/audio/transcriptions"
				if test.name == "translation" {
					path = "/audio/translations"
				}
				if wire.Method != http.MethodPost || wire.URL.Path != path || wire.Header.Get("Authorization") != "Bearer test-key" {
					t.Fatalf("upload identity: method=%s path=%s credential=%q", wire.Method, wire.URL.Path, wire.Header.Get("Authorization"))
				}
				if err := wire.ParseMultipartForm(1 << 20); err != nil {
					t.Error(err)
					return
				}
				defer wire.MultipartForm.RemoveAll()
				file, header, err := wire.FormFile("file")
				if err != nil {
					t.Error(err)
					return
				}
				defer file.Close()
				data, err := io.ReadAll(file)
				if err != nil {
					t.Error(err)
				}
				if header.Filename != "audio.mp3" || header.Header.Get("Content-Type") != "audio/mpeg" || string(data) != "FAKE-AUDIO" {
					t.Errorf("multipart file = %q, %q, %q", header.Filename, header.Header.Get("Content-Type"), data)
				}
			})
			t.Cleanup(srv.Close)
			model, err := test.newModel(srv.URL)
			if err != nil {
				t.Fatal(err)
			}
			audio, err := media.NewBytes("audio/mpeg", []byte("FAKE-AUDIO"))
			if err != nil {
				t.Fatal(err)
			}
			request, err := transcription.NewRequest(audio)
			if err != nil {
				t.Fatal(err)
			}
			response, err := model.Call(t.Context(), request)
			if err != nil {
				t.Fatalf("Call: %v", err)
			}
			if response.Output == nil || response.Output.Text != test.want {
				t.Fatalf("text = %v; want %q", response.Output, test.want)
			}
		})
	}
}

func TestUnnamedAudioIsNamedAfterItsFormat(t *testing.T) {
	for mimeType, want := range map[string]string{
		"audio/x-wav": "audio.wav",
		"video/mp4":   "audio.mp4",
		"audio/aac":   "audio.aac",
	} {
		t.Run(mimeType, func(t *testing.T) {
			var filename string
			server := modeltest.JSONServer(http.StatusOK, `{"text":"hello"}`, func(wire *http.Request) {
				_, header, err := wire.FormFile("file")
				if err != nil {
					t.Error(err)
					return
				}
				filename = header.Filename
			})
			t.Cleanup(server.Close)
			model, err := openaiprotocol.NewTranscriptionModel(t.Context(), openaiprotocol.TranscriptionModelConfig{
				Provider: "openai", APIKey: "test-key", DefaultOptions: transcription.Options{Model: "whisper-1"}, BaseURL: server.URL,
			})
			if err != nil {
				t.Fatal(err)
			}
			audio, err := media.NewBytes(mimeType, []byte("audio"))
			if err != nil {
				t.Fatal(err)
			}
			if _, err := model.Call(t.Context(), &transcription.Request{Audio: audio}); err != nil || filename != want {
				t.Fatalf("file name = %q, error = %v, want %q", filename, err, want)
			}
		})
	}
}
