package gladia_test

import (
	"errors"
	"net/http"
	"testing"

	"github.com/Tangerg/scope/core/media"
	"github.com/Tangerg/scope/core/modeltest"
	"github.com/Tangerg/scope/core/transcription"
	"github.com/Tangerg/scope/models/gladia"
)

func TestTranscriptionRequiresReportedText(t *testing.T) {
	for _, test := range []struct {
		name, field string
		valid       bool
	}{
		{"missing", "", false}, {"null", `"full_transcript":null`, false}, {"empty", `"full_transcript":""`, true},
	} {
		t.Run(test.name, func(t *testing.T) {
			field := test.field

			server := modeltest.JSONServer(http.StatusOK, `{"id":"job","status":"done","result":{"transcription":{`+field+`}}}`)
			defer server.Close()
			model, err := gladia.NewTranscriptionModel(t.Context(), gladia.TranscriptionModelConfig{APIKey: "test", BaseURL: server.URL, DefaultOptions: transcription.Options{Model: gladia.ModelSolaria1}})
			if err != nil {
				t.Fatal(err)
			}
			audio, err := media.NewURI("audio/mpeg", "https://example.com/audio.mp3")
			if err != nil {
				t.Fatal(err)
			}
			request, err := transcription.NewRequest(audio)
			if err != nil {
				t.Fatal(err)
			}
			response, err := model.Call(t.Context(), request)
			if !test.valid {
				if !errors.Is(err, transcription.ErrInvalidResponse) {
					t.Fatalf("response=%v error=%v", response, err)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			if response.Output.Text != "" {
				t.Fatalf("text=%q", response.Output.Text)
			}
			if response.Output.Metadata.Len() != 0 || response.Metadata.Extra.Len() != 1 {
				t.Fatalf("output metadata=%v extra=%v", response.Output.Metadata, response.Metadata.Extra)
			}
		})
	}
}
