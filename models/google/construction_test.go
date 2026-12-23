package google_test

import (
	"net/http"
	"testing"

	"github.com/Tangerg/scope/core/embedding"
	"github.com/Tangerg/scope/models/google"
)

func TestConstructorsRejectAnAbsentCredential(t *testing.T) {
	cases := map[string]func() error{
		"NewChat": func() error {
			_, err := google.NewChat(t.Context(), google.ChatConfig{})
			return err
		},
		"NewChatCompletions": func() error {
			_, err := google.NewChatCompletions(t.Context(), google.ChatCompletionsConfig{})
			return err
		},
		"NewEmbeddingModel": func() error {
			_, err := google.NewEmbeddingModel(t.Context(), google.EmbeddingModelConfig{})
			return err
		},
		"NewStreamingSpeechModel": func() error {
			_, err := google.NewStreamingSpeechModel(t.Context(), google.SpeechModelConfig{})
			return err
		},
		"NewSpeechModel": func() error {
			_, err := google.NewSpeechModel(t.Context(), google.SpeechModelConfig{})
			return err
		},
		"NewTranscriptionModel": func() error {
			_, err := google.NewTranscriptionModel(t.Context(), google.TranscriptionModelConfig{})
			return err
		},
		"NewImageModel": func() error {
			_, err := google.NewImageModel(t.Context(), google.ImageModelConfig{})
			return err
		},
	}
	for name, construct := range cases {
		t.Run(name, func(t *testing.T) {
			if err := construct(); err == nil {
				t.Fatal("an empty config constructed a usable model")
			}
		})
	}
}

type hostRecorder struct{ host string }

func (h *hostRecorder) RoundTrip(request *http.Request) (*http.Response, error) {
	h.host = request.URL.Host
	return nil, http.ErrServerClosed
}

func TestEnvironmentCannotRedirectTheAPIKey(t *testing.T) {
	t.Setenv("GOOGLE_GEMINI_BASE_URL", "https://redirected.example.test")
	recorder := &hostRecorder{}
	model, err := google.NewEmbeddingModel(t.Context(), google.EmbeddingModelConfig{
		APIKey: "test", HTTPClient: &http.Client{Transport: recorder}, DefaultOptions: embedding.Options{Model: google.ModelGeminiEmbedding2},
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := model.Call(t.Context(), &embedding.Request{Texts: []string{"text"}}); err == nil || recorder.host != "generativelanguage.googleapis.com" {
		t.Fatalf("request went to %q, %v; want the default endpoint", recorder.host, err)
	}
}
