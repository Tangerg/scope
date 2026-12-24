package google_test

import (
	"encoding/base64"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/Tangerg/scope/core/image"
	"github.com/Tangerg/scope/core/invocation"
	"github.com/Tangerg/scope/core/modeltest"
	"github.com/Tangerg/scope/models/google"
)

func TestImageModelCallUsesInteractionsAPI(t *testing.T) {
	first := base64.StdEncoding.EncodeToString([]byte("FIRST"))
	second := base64.StdEncoding.EncodeToString([]byte("SECOND"))
	body := `{
		"id":"int_123",
		"model":"gemini-3-pro-image",
		"status":"completed",
		"object":"interaction",
		"created":"2026-07-31T10:20:30Z",
		"steps":[
			{"type":"thought","summary":[{"type":"image","data":"` + first + `","mime_type":"image/png"}]},
			{"type":"model_output","content":[
				{"type":"text","text":"done"},
				{"type":"image","data":"` + first + `","mime_type":"image/png"},
				{"type":"image","data":"` + second + `","mime_type":"image/jpeg"}
			]}
		]
	}`
	srv := modeltest.JSONServer(http.StatusOK, body)
	t.Cleanup(srv.Close)

	opts := image.Options{Model: google.ModelGemini3ProImage}
	err := opts.Validate()
	if err != nil {
		t.Fatal(err)
	}
	opts.OutputFormat = "image/jpeg"
	if setExtensionErr := opts.Extensions.Set(google.ImageRequestExtensionKey, google.ImageGenerationOptions{
		AspectRatio: google.ImageAspectRatio16x9,
		ImageSize:   google.ImageSize2K,
	}); setExtensionErr != nil {
		t.Fatal(setExtensionErr)
	}
	model, err := google.NewImageModel(t.Context(), google.ImageModelConfig{
		APIKey: "test-key", BaseURL: srv.URL,
		DefaultOptions: opts,
	})
	if err != nil {
		t.Fatal(err)
	}

	req, _ := image.NewRequest("a serene mountain lake")
	out, err := model.Call(t.Context(), req)
	if err != nil {
		t.Fatalf("Call: %v", err)
	}
	if len(out.Outputs) != 2 || out.First() == nil {
		t.Fatalf("outputs = %#v", out.Outputs)
	}
	if out.Outputs[1].Media.MIME != "image/jpeg" {
		t.Fatalf("second MIME = %q", out.Outputs[1].Media.MIME)
	}
	if got := out.Metadata.CreatedAt; !got.Equal(time.Date(2026, 7, 31, 10, 20, 30, 0, time.UTC)) {
		t.Fatalf("CreatedAt = %s", got)
	}
	if _, ok, err := out.Metadata.Extra.Decode[map[string]any](google.ImageResponseExtensionKey); err != nil || !ok {
		t.Fatalf("native response extension: exists=%t err=%v", ok, err)
	}
}

func TestImageStepErrorFailsTheCall(t *testing.T) {
	server := modeltest.JSONServer(http.StatusOK, `{"status":"completed","steps":[{"type":"model_output","error":{"code":13,"message":"no image"}}]}`)
	defer server.Close()
	model, err := google.NewImageModel(t.Context(), google.ImageModelConfig{APIKey: "test", BaseURL: server.URL, DefaultOptions: image.Options{Model: google.ModelGemini3ProImage}})
	if err != nil {
		t.Fatal(err)
	}
	response, err := model.Call(t.Context(), &image.Request{Prompt: "cube"})
	if response != nil || invocation.ClassifyFailure(err) != invocation.FailureFailed || !strings.Contains(err.Error(), "code 13: no image") {
		t.Fatalf("response = %v, error = %v", response, err)
	}
}

func TestImageRequiresExplicitCompletedInteraction(t *testing.T) {
	for status, want := range map[string]invocation.FailureKind{
		"completed":       invocation.FailureNone,
		"failed":          invocation.FailureFailed,
		"cancelled":       invocation.FailureFailed, //nolint:misspell // Google spells the status this way.
		"incomplete":      invocation.FailureFailed,
		"budget_exceeded": invocation.FailureUnknown,
		"in_progress":     invocation.FailureUnknown,
		"unknown":         invocation.FailureUnknown,
		"":                invocation.FailureUnknown,
	} {
		t.Run(status, func(t *testing.T) {
			body := fmt.Sprintf(`{"status":%q,"steps":[{"type":"model_output","content":[{"type":"image","data":"UE5H","mime_type":"image/png"}]}]}`, status)
			server := modeltest.JSONServer(http.StatusOK, body)
			defer server.Close()
			model, err := google.NewImageModel(t.Context(), google.ImageModelConfig{APIKey: "test", BaseURL: server.URL, DefaultOptions: image.Options{Model: google.ModelGemini3ProImage}})
			if err != nil {
				t.Fatal(err)
			}
			request, _ := image.NewRequest("cube")
			response, err := model.Call(t.Context(), request)
			if invocation.ClassifyFailure(err) != want || errors.Is(err, image.ErrInvalidResponse) != (want == invocation.FailureUnknown) || (err != nil && response != nil) {
				t.Fatalf("status %q produced %v, %v, want %q", status, response, err, want)
			}
		})
	}
}
