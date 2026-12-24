package protocol_test

import (
	"encoding/base64"
	jsonv2 "encoding/json/v2"
	"fmt"
	"net/http"
	"slices"
	"testing"

	"github.com/Tangerg/scope/core/modeltest"
	"github.com/Tangerg/scope/core/speech"
	"github.com/Tangerg/scope/models/google/internal/protocol"
)

func TestSpeechModel_Call_Mock(t *testing.T) {
	audioB64 := base64.StdEncoding.EncodeToString([]byte("FAKE-PCM"))
	body := `{
  "candidates": [{
    "content": {"role": "model", "parts": [{"inlineData": {"mimeType": "audio/L16;rate=24000", "data": "` + audioB64 + `"}}]},
    "finishReason": "STOP"
  }],
  "usageMetadata": {"promptTokenCount": 4, "candidatesTokenCount": 0, "totalTokenCount": 4}
}`
	srv := modeltest.JSONServer(http.StatusOK, body)
	t.Cleanup(srv.Close)

	opts := speech.Options{Model: protocol.ModelGemini38FlashTTS}
	err := opts.Validate()
	if err != nil {
		t.Fatal(err)
	}
	m, err := protocol.NewSpeechModel(t.Context(), protocol.SpeechModelConfig{
		Provider:       "google",
		Client:         protocol.ClientConfig{APIKey: "test-key", BaseURL: srv.URL},
		DefaultOptions: opts,
	})
	if err != nil {
		t.Fatal(err)
	}

	req, _ := speech.NewRequest("hello world")
	out, err := m.Call(t.Context(), req)
	if err != nil {
		t.Fatalf("Call: %v", err)
	}
	if out.Output == nil || out.Output.MIME != "audio/l16; rate=24000" {
		t.Fatalf("output = %#v, want the canonical declared PCM type", out.Output)
	}
}

func TestSpeechStreamUsesIncrementalEndpoint(t *testing.T) {
	srv := modeltest.MuxServer(modeltest.Route{Method: "POST", Contains: ":streamGenerateContent", Handle: func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		for _, audio := range []string{"first", "second"} {
			fmt.Fprintf(w, "data: {\"candidates\":[{\"content\":{\"role\":\"model\",\"parts\":[{\"inlineData\":{\"mimeType\":\"audio/L16\",\"data\":%q}}]}}]}\n\n", base64.StdEncoding.EncodeToString([]byte(audio)))
		}
		fmt.Fprint(w, "data: {\"candidates\":[{\"finishReason\":\"STOP\"}]}\n\n")
	}})
	t.Cleanup(srv.Close)
	model, err := protocol.NewSpeechModel(t.Context(), protocol.SpeechModelConfig{
		Provider: "google", Client: protocol.ClientConfig{APIKey: "test", BaseURL: srv.URL},
		DefaultOptions: speech.Options{Model: protocol.ModelGemini38FlashTTS},
	})
	if err != nil {
		t.Fatal(err)
	}
	req, _ := speech.NewRequest("hello")
	var chunks []string
	for response, err := range model.Stream(t.Context(), req) {
		if err != nil {
			t.Fatal(err)
		}
		chunks = append(chunks, string(response.Output.Audio))
	}
	if !slices.Equal(chunks, []string{"first", "second"}) {
		t.Fatalf("chunks = %q", chunks)
	}
}

func TestSpeechNamesEveryKindOfVoice(t *testing.T) {
	for _, voice := range []string{"Kore", "voice_designed", "voicekey_replicated"} {
		t.Run(voice, func(t *testing.T) {
			srv := modeltest.MuxServer(modeltest.Route{Method: "POST", Contains: ":generateContent", Handle: func(w http.ResponseWriter, r *http.Request) {
				var body struct {
					Config struct {
						Speech struct {
							Voice map[string]any `json:"voiceConfig"`
						} `json:"speechConfig"`
					} `json:"generationConfig"`
				}
				if err := jsonv2.UnmarshalRead(r.Body, &body); err != nil {
					t.Error(err)
				}
				if got := body.Config.Speech.Voice; len(got) != 1 || got["voice"] != voice {
					t.Errorf("voiceConfig = %v, want voice %q alone", got, voice)
				}
				w.Header().Set("Content-Type", "application/json")
				fmt.Fprint(w, `{"candidates":[{"content":{"parts":[{"inlineData":{"mimeType":"audio/wav","data":"YQ=="}}]},"finishReason":"STOP"}]}`)
			}})
			t.Cleanup(srv.Close)
			model, err := protocol.NewSpeechModel(t.Context(), protocol.SpeechModelConfig{
				Provider: "google", Client: protocol.ClientConfig{APIKey: "test", BaseURL: srv.URL},
				DefaultOptions: speech.Options{Model: protocol.ModelGemini38FlashTTS, Voice: voice},
			})
			if err != nil {
				t.Fatal(err)
			}
			if _, err := model.Call(t.Context(), &speech.Request{Text: "hello"}); err != nil {
				t.Fatal(err)
			}
		})
	}
}
