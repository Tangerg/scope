package blackforestlabs_test

import (
	jsonv2 "encoding/json/v2"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/Tangerg/scope/core/image"
	"github.com/Tangerg/scope/core/metadata"
	"github.com/Tangerg/scope/models/blackforestlabs"
)

func TestImageRejectsUnsupportedNativeFieldsBeforeIO(t *testing.T) {
	for _, field := range []string{"prompt", "width", "height", "seed", "output_format", "unknown_field"} {
		for _, defaults := range []bool{false, true} {
			t.Run(field+map[bool]string{false: "/request", true: "/defaults"}[defaults], func(t *testing.T) {
				requests := 0
				server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
					requests++
					writer.WriteHeader(http.StatusBadRequest)
				}))
				defer server.Close()
				native := map[string]any{field: nil}
				if strings.HasPrefix(field, "config.") {
					native = map[string]any{"config": map[string]any{strings.TrimPrefix(field, "config."): nil}}
				}
				var extensions metadata.Extensions
				if err := extensions.Set(blackforestlabs.ImageRequestExtensionKey, native); err != nil {
					t.Fatal(err)
				}
				options := image.Options{Model: "flux-pro-1.1"}
				request, err := image.NewRequest("current prompt")
				if err != nil {
					t.Fatal(err)
				}
				if defaults {
					options.Extensions = extensions
				} else {
					request.Options.Extensions = extensions
				}
				model, err := blackforestlabs.NewImageModel(t.Context(), blackforestlabs.ImageModelConfig{APIKey: "test", BaseURL: server.URL, DefaultOptions: options})
				// A default refused at construction never reaches a call.
				if !defaults {
					if err != nil {
						t.Fatal(err)
					}
					_, err = model.Call(t.Context(), request)
				}
				refused := errors.Is(err, jsonv2.ErrUnknownName)
				if field == "unknown_field" {
					refused = err != nil && strings.Contains(err.Error(), "unknown")
				}
				if !refused || requests != 0 {
					t.Fatalf("native field accepted: requests=%d err=%v", requests, err)
				}
			})
		}
	}
}
