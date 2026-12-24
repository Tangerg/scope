package vertexai_test

import (
	"encoding/base64"
	"encoding/json/jsontext"
	jsonv2 "encoding/json/v2"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"google.golang.org/genai"

	"github.com/Tangerg/scope/core/image"
	"github.com/Tangerg/scope/core/invocation"
	"github.com/Tangerg/scope/core/metadata"
	"github.com/Tangerg/scope/models/google/vertexai"
)

func newImageModel(t *testing.T, server *httptest.Server) *vertexai.ImageModel {
	t.Helper()
	model, err := vertexai.NewImageModel(t.Context(), vertexai.ImageModelConfig{
		Client: vertexai.ClientConfig{
			Project: "test-project", Location: vertexai.LocationGlobal,
			BaseURL: server.URL, HTTPClient: server.Client(),
		},
		DefaultOptions: image.Options{Model: vertexai.ModelGeminiNanoBanana3},
	})
	if err != nil {
		t.Fatal(err)
	}
	return model
}

func TestImageModelUsesVertexGenerateContent(t *testing.T) {
	imageData := base64.StdEncoding.EncodeToString([]byte("PNG"))
	server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		if !strings.Contains(request.URL.Path, ":generateContent") {
			t.Errorf("path = %q", request.URL.Path)
		}
		var body map[string]any
		if err := jsonv2.UnmarshalRead(request.Body, &body); err != nil {
			t.Errorf("decode request: %v", err)
		}
		generationConfig, _ := body["generationConfig"].(map[string]any)
		modalities, _ := generationConfig["responseModalities"].([]any)
		if len(modalities) != 1 || modalities[0] != "IMAGE" {
			t.Errorf("responseModalities = %#v", modalities)
		}
		writer.Header().Set("Content-Type", "application/json")
		_, _ = writer.Write([]byte(`{
			"responseId":"response-1",
			"modelVersion":"gemini-nano-banana-3",
			"candidates":[{"finishReason":"STOP","content":{"role":"model","parts":[
				{"thought":true,"inlineData":{"mimeType":"image/png","data":"` + imageData + `"}},
				{"text":"done"},
				{"inlineData":{"mimeType":"image/png","data":"` + imageData + `"}}
			]}}]
		}`))
	}))
	t.Cleanup(server.Close)

	request, _ := image.NewRequest("a scope in snow")
	response, err := newImageModel(t, server).Call(t.Context(), request)
	if err != nil {
		t.Fatal(err)
	}
	if len(response.Outputs) != 1 || string(response.Outputs[0].Media.Source.Bytes) != "PNG" {
		t.Fatalf("outputs = %#v", response.Outputs)
	}
}

func TestImageRequiresStopForEveryCandidate(t *testing.T) {
	for reason, want := range map[string]invocation.FailureKind{
		"STOP": invocation.FailureNone, "MAX_TOKENS": invocation.FailureFailed, "SAFETY": invocation.FailureFailed,
		"OTHER": invocation.FailureFailed, "unknown": invocation.FailureFailed, "": invocation.FailureUnknown,
	} {
		t.Run(reason, func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Content-Type", "application/json")
				_, _ = fmt.Fprintf(w, `{"candidates":[{"finishReason":%q,"content":{"parts":[{"inlineData":{"mimeType":"image/png","data":"UE5H"}}]}}]}`, reason)
			}))
			defer server.Close()
			request, _ := image.NewRequest("cube")
			response, err := newImageModel(t, server).Call(t.Context(), request)
			if invocation.ClassifyFailure(err) != want || errors.Is(err, image.ErrInvalidResponse) != (want == invocation.FailureUnknown) || (err != nil && response != nil) {
				t.Fatalf("finish %q produced %v, %v, want %q", reason, response, err, want)
			}
		})
	}
}

func TestImageControlsReachTheRequest(t *testing.T) {
	for _, test := range []struct {
		name    string
		options image.Options
		native  vertexai.ImageGenerationOptions
		want    string
	}{
		{name: "none", want: `{}`},
		{name: "people", native: vertexai.ImageGenerationOptions{PersonGeneration: vertexai.ImagePersonGenerationAllowNone, ProminentPeople: genai.ProminentPeopleBlockProminentPeople},
			want: `{"personGeneration":"ALLOW_NONE","prominentPeople":"BLOCK_PROMINENT_PEOPLE"}`},
		{name: "size class", native: vertexai.ImageGenerationOptions{AspectRatio: "4:5", ImageSize: "8K", Background: genai.BackgroundTransparent},
			want: `{"aspectRatio":"4:5","background":"TRANSPARENT","imageSize":"8K"}`},
		{name: "pixels", options: image.Options{Width: new(int64(1536)), Height: new(int64(640))}, want: `{"imageSize":"1536x640"}`},
		{name: "output", options: image.Options{OutputFormat: "image/webp"}, native: vertexai.ImageGenerationOptions{OutputCompressionQuality: new(int32(75))},
			want: `{"imageOutputOptions":{"compressionQuality":75,"mimeType":"image/webp"}}`},
	} {
		t.Run(test.name, func(t *testing.T) {
			var wire struct {
				GenerationConfig struct {
					Image jsontext.Value `json:"imageConfig"`
				} `json:"generationConfig"`
			}
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if err := jsonv2.UnmarshalRead(r.Body, &wire); err != nil {
					t.Error(err)
				}
				w.Header().Set("Content-Type", "application/json")
				fmt.Fprint(w, `{"candidates":[{"finishReason":"STOP","content":{"parts":[{"inlineData":{"mimeType":"image/png","data":"UE5H"}}]}}]}`)
			}))
			defer server.Close()
			request := &image.Request{Prompt: "cube", Options: test.options}
			if err := request.Options.Extensions.Set(vertexai.ImageRequestExtensionKey, test.native); err != nil {
				t.Fatal(err)
			}
			if _, err := newImageModel(t, server).Call(t.Context(), request); err != nil {
				t.Fatal(err)
			}
			if err := wire.GenerationConfig.Image.Canonicalize(); err != nil || string(wire.GenerationConfig.Image) != test.want {
				t.Fatalf("image config = %s, %v, want %s", wire.GenerationConfig.Image, err, test.want)
			}
		})
	}
}

func TestImageRefusesWhatVertexHasNoFieldFor(t *testing.T) {
	var calls atomic.Int64
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		calls.Add(1)
		w.WriteHeader(http.StatusBadRequest)
	}))
	defer server.Close()
	model := newImageModel(t, server)
	for _, test := range []struct {
		name    string
		options image.Options
		native  vertexai.ImageGenerationOptions
		want    error
	}{
		{name: "width alone", options: image.Options{Width: new(int64(1536))}},
		{name: "height alone", options: image.Options{Height: new(int64(640))}},
		{name: "two sizes", options: image.Options{Width: new(int64(1536)), Height: new(int64(640))}, native: vertexai.ImageGenerationOptions{ImageSize: "2K"}, want: metadata.ErrCoreOwnedField},
		{name: "negative prompt", options: image.Options{NegativePrompt: "blurry"}},
		{name: "seed beyond the wire type", options: image.Options{Seed: new(int64(1 << 31))}},
	} {
		t.Run(test.name, func(t *testing.T) {
			request := &image.Request{Prompt: "cube", Options: test.options}
			if err := request.Options.Extensions.Set(vertexai.ImageRequestExtensionKey, test.native); err != nil {
				t.Fatal(err)
			}
			response, err := model.Call(t.Context(), request)
			if response != nil || invocation.ClassifyFailure(err) != invocation.FailureNotExecuted || calls.Load() != 0 {
				t.Fatalf("response = %v, error = %v, calls = %d", response, err, calls.Load())
			}
			if test.want != nil && !errors.Is(err, test.want) {
				t.Fatalf("error = %v, want %v", err, test.want)
			}
		})
	}
}
