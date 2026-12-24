package google_test

import (
	"bytes"
	"encoding/json"
	"encoding/json/jsontext"
	jsonv2 "encoding/json/v2"
	"fmt"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"

	"github.com/Tangerg/scope/core/image"
	"github.com/Tangerg/scope/core/invocation"
	"github.com/Tangerg/scope/core/media"
	"github.com/Tangerg/scope/models/google"
)

func TestImageRejectsUnsupportedNativeOptions(t *testing.T) {
	for _, encoded := range []string{`null`, `{"seed":7}`, `{"google_search":{"unknown":true}}`, `{"safety_settings":[{"unknown":true}]}`} {
		defaults := image.Options{Model: google.ModelGemini3ProImage}
		if err := defaults.Extensions.Set(google.ImageRequestExtensionKey, json.RawMessage(encoded)); err != nil {
			t.Fatal(err)
		}
		if model, err := google.NewImageModel(t.Context(), google.ImageModelConfig{APIKey: "test-key", DefaultOptions: defaults}); err == nil || model != nil {
			t.Fatalf("image options accepted unsupported data: %s", encoded)
		}
	}
}

func TestImagePublicOptionsProjectOntoTheInteractionsRequest(t *testing.T) {
	wire := make(chan json.RawMessage, 1)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost || r.URL.Path != "/v1beta/interactions" || r.Header.Get("x-goog-api-key") != "test-key" {
			t.Errorf("wrong Interactions boundary: %s %s", r.Method, r.URL)
		}
		var body json.RawMessage
		if err := jsonv2.UnmarshalRead(r.Body, &body); err != nil {
			t.Error(err)
		}
		wire <- body
		w.Header().Set("Content-Type", "application/json")
		_, _ = fmt.Fprint(w, `{"id":"result","status":"completed","steps":[{"type":"model_output","content":[{"type":"image","uri":"https://assets.example/result.jpg","mime_type":"image/jpeg"}]}]}`)
	}))
	defer server.Close()
	inline, err := media.NewBytes("image/png", []byte{1, 2, 3})
	if err != nil {
		t.Fatal(err)
	}
	linked, err := media.NewURI("image/jpeg", "https://assets.example/input.jpg")
	if err != nil {
		t.Fatal(err)
	}
	defaults := image.Options{Model: google.ModelGemini3ProImage, OutputFormat: "image/jpeg", Seed: new(int64(0))}
	options := google.ImageGenerationOptions{
		AspectRatio: google.ImageAspectRatio16x9, ImageSize: google.ImageSize2K, Background: google.ImageBackgroundTransparent, Delivery: google.ImageDeliveryURI,
		PreviousInteractionID: "previous", Store: new(false), ThinkingLevel: google.ImageThinkingLevelHigh,
		ThinkingSummaries: google.ImageThinkingSummaryModeNone, ServiceTier: google.ImageServiceTierPriority,
		Labels: map[string]string{"purpose": "test"}, InputImages: []*media.Media{inline, linked},
		GoogleSearch:   &google.ImageGoogleSearchOptions{SearchTypes: []google.ImageSearchType{google.ImageSearchTypeWeb, google.ImageSearchTypeImage}},
		SafetySettings: []google.ImageSafetySetting{{Type: google.ImageSafetyCategoryHateSpeech, Threshold: google.ImageSafetyThresholdBlockMediumAndAbove, Method: google.ImageSafetyMethodProbability}},
	}
	if extensionErr := defaults.Extensions.Set(google.ImageRequestExtensionKey, options); extensionErr != nil {
		t.Fatal(extensionErr)
	}
	model, err := google.NewImageModel(t.Context(), google.ImageModelConfig{APIKey: "test-key", BaseURL: server.URL, HTTPClient: server.Client(), DefaultOptions: defaults})
	if err != nil {
		t.Fatal(err)
	}
	if extensionErr := defaults.Extensions.Set(google.ImageRequestExtensionKey, google.ImageGenerationOptions{ImageSize: google.ImageSize4K}); extensionErr != nil {
		t.Fatal(extensionErr)
	}
	result, err := model.Call(t.Context(), &image.Request{Prompt: "edit the images"})
	if err != nil {
		t.Fatal(err)
	}
	if len(result.Outputs) != 1 || result.First().Media.Source.URI != "https://assets.example/result.jpg" {
		t.Fatalf("URI image result = %+v", result.Outputs)
	}
	want := jsontext.Value(`{
		"model":"gemini-3-pro-image",
		"input":[{"type":"text","text":"edit the images"},{"type":"image","data":"AQID","mime_type":"image/png"},{"type":"image","uri":"https://assets.example/input.jpg","mime_type":"image/jpeg"}],
		"tools":[{"type":"google_search","search_types":["web_search","image_search"]}],
		"response_format":{"type":"image","mime_type":"image/jpeg","aspect_ratio":"16:9","image_size":"2K","background":"transparent","delivery":"uri"},
		"store":false,"generation_config":{"seed":0,"thinking_level":"high","thinking_summaries":"none"},
		"previous_interaction_id":"previous","labels":{"purpose":"test"},
		"safety_settings":[{"type":"hate_speech","threshold":"block_medium_and_above","method":"probability"}],"service_tier":"priority"
	}`)
	got := jsontext.Value(<-wire)
	if err := want.Canonicalize(); err != nil {
		t.Fatal(err)
	}
	if err := got.Canonicalize(); err != nil || !bytes.Equal(got, want) {
		t.Fatalf("Interactions request = %s, want %s, error=%v", got, want, err)
	}
}

func TestImageOptionAdmissionPrecedesProviderIO(t *testing.T) {
	var calls atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		calls.Add(1)
		w.WriteHeader(http.StatusBadRequest)
	}))
	defer server.Close()
	model, err := google.NewImageModel(t.Context(), google.ImageModelConfig{APIKey: "test", BaseURL: server.URL, DefaultOptions: image.Options{Model: google.ModelGeminiNanoBanana3}})
	if err != nil {
		t.Fatal(err)
	}
	for _, test := range []struct {
		name    string
		options image.Options
		native  string
	}{
		{name: "width", options: image.Options{Width: new(int64(1024))}},
		{name: "height", options: image.Options{Height: new(int64(1024))}},
		{name: "negative prompt", options: image.Options{NegativePrompt: "blurry"}},
		{name: "input without a MIME type", native: `{"input_images":[{"source":{"kind":"uri","uri":"https://assets.example/image.png"}}]}`},
		{name: "input that is not an image", native: `{"input_images":[{"mime":"audio/wav","source":{"kind":"uri","uri":"https://assets.example/sound.wav"}}]}`},
	} {
		t.Run(test.name, func(t *testing.T) {
			request := &image.Request{Prompt: "edit an image", Options: test.options}
			if test.native != "" {
				if err := request.Options.Extensions.Set(google.ImageRequestExtensionKey, json.RawMessage(test.native)); err != nil {
					t.Fatal(err)
				}
			}
			result, err := model.Call(t.Context(), request)
			if result != nil || invocation.ClassifyFailure(err) != invocation.FailureNotExecuted || calls.Load() != 0 {
				t.Fatalf("invalid option reached I/O: result=%v error=%v calls=%d", result, err, calls.Load())
			}
		})
	}
}
