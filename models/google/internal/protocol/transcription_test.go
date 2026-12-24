package protocol_test

import (
	"encoding/json"
	"encoding/json/jsontext"
	jsonv2 "encoding/json/v2"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/Tangerg/scope/core/media"
	"github.com/Tangerg/scope/core/metadata"
	"github.com/Tangerg/scope/core/modeltest"
	"github.com/Tangerg/scope/core/transcription"
	"github.com/Tangerg/scope/models/google/internal/protocol"
)

func newTranscription(t *testing.T, server *httptest.Server) *protocol.TranscriptionModel {
	t.Helper()
	model, err := protocol.NewTranscriptionModel(t.Context(), protocol.TranscriptionModelConfig{
		Provider:       protocol.GoogleProvider,
		Client:         protocol.ClientConfig{APIKey: "test-key", BaseURL: server.URL},
		DefaultOptions: transcription.Options{Model: protocol.ModelGeminiTranscribe1},
	})
	if err != nil {
		t.Fatal(err)
	}
	return model
}

func TestTranscriptionSendsTheAudioAlone(t *testing.T) {
	inline, err := media.NewBytes("audio/mpeg", []byte("abc"))
	if err != nil {
		t.Fatal(err)
	}
	uploaded, err := media.NewURI("audio/wav", "https://files.example/recording")
	if err != nil {
		t.Fatal(err)
	}
	const inlinePart = `{"inlineData":{"data":"YWJj","mimeType":"audio/mpeg"}}`
	for _, test := range []struct {
		name     string
		audio    *media.Media
		language string
		native   string
		part     string
		settings string
	}{
		{name: "inline", audio: inline, part: inlinePart},
		{name: "uploaded", audio: uploaded, part: `{"fileData":{"fileUri":"https://files.example/recording","mimeType":"audio/wav"}}`},
		{name: "language", audio: inline, language: "es", part: inlinePart, settings: `{"languageCodes":["es"]}`},
		{name: "language with native settings", audio: inline, language: "es", native: `{"audioTranscriptionConfig":{"diarization":true}}`,
			part: inlinePart, settings: `{"diarization":true,"languageCodes":["es"]}`},
	} {
		t.Run(test.name, func(t *testing.T) {
			var wire struct {
				Contents          jsontext.Value `json:"contents"`
				SystemInstruction jsontext.Value `json:"systemInstruction"`
				Config            struct {
					Transcription jsontext.Value `json:"audioTranscriptionConfig"`
				} `json:"generationConfig"`
			}
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if err := jsonv2.UnmarshalRead(r.Body, &wire); err != nil {
					t.Error(err)
				}
				w.Header().Set("Content-Type", "application/json")
				fmt.Fprint(w, `{"candidates":[{"content":{"parts":[{"text":"hola"}]},"finishReason":"STOP"}]}`)
			}))
			defer server.Close()
			request := &transcription.Request{Audio: test.audio, Options: transcription.Options{Language: test.language}}
			if test.native != "" {
				if err := request.Options.Extensions.Set(protocol.TranscriptionRequestExtensionKey, json.RawMessage(test.native)); err != nil {
					t.Fatal(err)
				}
			}
			response, err := newTranscription(t, server).Call(t.Context(), request)
			if err != nil || response.Output.Text != "hola" {
				t.Fatalf("response = %v, %v", response, err)
			}
			if err := wire.Contents.Canonicalize(); err != nil {
				t.Fatal(err)
			}
			if want := `[{"parts":[` + test.part + `],"role":"user"}]`; string(wire.Contents) != want || wire.SystemInstruction != nil {
				t.Fatalf("contents = %s, system instruction = %s, want %s alone", wire.Contents, wire.SystemInstruction, want)
			}
			if test.settings == "" {
				if wire.Config.Transcription != nil {
					t.Fatalf("settings = %s, want none", wire.Config.Transcription)
				}
				return
			}
			if err := wire.Config.Transcription.Canonicalize(); err != nil || string(wire.Config.Transcription) != test.settings {
				t.Fatalf("settings = %s, %v, want %s", wire.Config.Transcription, err, test.settings)
			}
		})
	}
}

func TestTranscriptionLanguageHasOneOwner(t *testing.T) {
	server := modeltest.JSONServer(http.StatusOK, `{}`)
	defer server.Close()
	audio, err := media.NewBytes("audio/mpeg", []byte("abc"))
	if err != nil {
		t.Fatal(err)
	}
	request := &transcription.Request{Audio: audio, Options: transcription.Options{Language: "es"}}
	if err := request.Options.Extensions.Set(protocol.TranscriptionRequestExtensionKey, json.RawMessage(`{"audioTranscriptionConfig":{"languageCodes":["pt-BR"]}}`)); err != nil {
		t.Fatal(err)
	}
	if _, err := newTranscription(t, server).Call(t.Context(), request); !errors.Is(err, metadata.ErrCoreOwnedField) {
		t.Fatalf("error = %v, want %v", err, metadata.ErrCoreOwnedField)
	}
}

func TestTranscriptJoinsWhatGeminiReports(t *testing.T) {
	for _, test := range []struct{ name, parts, want string }{
		{"text", `[{"text":"hello "},{"text":"world"}]`, "hello world"},
		{"text and its details", `[{"text":"hello world","audioTranscription":{"text":"hello world","languageCode":"en"}}]`, "hello world"},
		{"segments", `[
			{"audioTranscription":{"text":"Hello","speakerLabel":"spk:0","languageCode":"en","words":[{"word":"Hello","startOffset":"0.100s","endOffset":"0.400s"}]}},
			{"audioTranscription":{"text":""}},
			{"audioTranscription":{"text":"world","speakerLabel":"spk:1"}}]`, "Hello world"},
		{"cleared by a voice command", `[{"audioTranscription":{"text":""}}]`, ""},
	} {
		t.Run(test.name, func(t *testing.T) {
			server := modeltest.JSONServer(http.StatusOK, `{"candidates":[{"content":{"parts":`+test.parts+`},"finishReason":"STOP"}]}`)
			defer server.Close()
			audio, err := media.NewBytes("audio/mpeg", []byte("abc"))
			if err != nil {
				t.Fatal(err)
			}
			response, err := newTranscription(t, server).Call(t.Context(), &transcription.Request{Audio: audio})
			if err != nil || response.Output.Text != test.want {
				t.Fatalf("response = %v, %v; want text %q", response, err, test.want)
			}
			native, _, err := response.Metadata.Extra.Decode[struct {
				Candidates []struct {
					Content struct {
						Parts json.RawMessage `json:"parts"`
					} `json:"content"`
				} `json:"candidates"`
			}](protocol.TranscriptionResponseExtensionKey)
			if err != nil {
				t.Fatal(err)
			}
			var got, want any
			if err := errors.Join(jsonv2.Unmarshal(native.Candidates[0].Content.Parts, &got), jsonv2.Unmarshal([]byte(test.parts), &want)); err != nil || fmt.Sprint(got) != fmt.Sprint(want) {
				t.Fatalf("native parts = %v, want %v, error %v", got, want, err)
			}
		})
	}
}
