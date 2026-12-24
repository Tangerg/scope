package openai_test

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"net/http"
	"testing"

	"github.com/Tangerg/scope/core/image"
	"github.com/Tangerg/scope/core/media"
	"github.com/Tangerg/scope/core/modeltest"
)

func TestImageResponseUsesReportedOutputFormat(t *testing.T) {
	for _, test := range []struct {
		name, requested, reported, want string
	}{
		{name: "reported JPEG", reported: "jpeg", want: "image/jpeg"},
		{name: "reported WebP", reported: "webp", want: "image/webp"},
		{name: "reported PNG", reported: "png", want: "image/png"},
		{name: "provider reports actual format", requested: "image/png", reported: "jpeg", want: "image/jpeg"},
		{name: "request supplies unreported format", requested: "image/webp", want: "image/webp"},
		{name: "reported GIF", reported: "gif", want: "image/gif"},
		{name: "reported SVG", reported: "svg", want: "image/svg+xml"},
		{name: "provider default", want: "image/png"},
	} {
		t.Run(test.name, func(t *testing.T) {
			formatField := ""
			if test.reported != "" {
				formatField = fmt.Sprintf(`,"output_format":%q`, test.reported)
			}
			server := modeltest.JSONServer(http.StatusOK, `{"data":[{"b64_json":"aW1hZ2U="}]`+formatField+`}`)
			t.Cleanup(server.Close)
			model := newImageModel(t, server.URL, "image-model")
			request := &image.Request{Prompt: "an image", Options: image.Options{OutputFormat: media.Type(test.requested)}}
			response, err := model.Call(t.Context(), request)
			if err != nil {
				t.Fatal(err)
			}
			if response.First().Media.MIME != test.want {
				t.Fatalf("MIME=%q; want %q", response.First().Media.MIME, test.want)
			}
		})
	}
}

func TestImageRejectsMalformedReportedFormat(t *testing.T) {
	for _, format := range []string{`""`, `true`, `42`, `{}`, `[]`} {
		t.Run(format, func(t *testing.T) {
			server := modeltest.JSONServer(http.StatusOK, `{"data":[{"b64_json":"aW1hZ2U="}],"output_format":`+format+`}`)
			t.Cleanup(server.Close)
			model := newImageModel(t, server.URL, "image-model")
			response, err := model.Call(t.Context(), &image.Request{Prompt: "an image"})
			if response != nil || !errors.Is(err, image.ErrInvalidResponse) {
				t.Fatalf("response=%v error=%v", response, err)
			}
		})
	}
}

func TestImageRequestsAFormatByItsOpenAIName(t *testing.T) {
	for mediaType, name := range map[media.Type]string{"image/png": "png", "image/avif": "avif", "image/svg+xml": "svg"} {
		t.Run(name, func(t *testing.T) {
			var body []byte
			server := modeltest.JSONServer(http.StatusOK, `{"data":[{"b64_json":"aW1hZ2U="}]}`, func(request *http.Request) {
				body, _ = io.ReadAll(request.Body)
			})
			t.Cleanup(server.Close)
			model := newImageModel(t, server.URL, "image-model")
			response, err := model.Call(t.Context(), &image.Request{Prompt: "an image", Options: image.Options{OutputFormat: mediaType}})
			if err != nil || response.First().Media.MIME != string(mediaType) || !bytes.Contains(body, fmt.Appendf(nil, `"output_format":%q`, name)) {
				t.Fatalf("response=%v error=%v request=%s", response, err, body)
			}
		})
	}
}
