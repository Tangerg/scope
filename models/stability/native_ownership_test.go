package stability_test

import (
	jsonv2 "encoding/json/v2"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/Tangerg/scope/core/image"
	"github.com/Tangerg/scope/core/metadata"
	"github.com/Tangerg/scope/models/stability"
)

func TestImageRejectsNativeCoreFieldsBeforeIO(t *testing.T) {
	for _, field := range []string{"prompt", "negative_prompt", "seed", "output_format", "model"} {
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
				if err := extensions.Set(stability.RequestExtensionKey, native); err != nil {
					t.Fatal(err)
				}
				options := image.Options{Model: stability.ModelCore}
				request, err := image.NewRequest("current prompt")
				if err != nil {
					t.Fatal(err)
				}
				if defaults {
					options.Extensions = extensions
				} else {
					request.Options.Extensions = extensions
				}
				model, err := stability.NewImageModel(t.Context(), stability.ImageModelConfig{APIKey: "test", BaseURL: server.URL, DefaultOptions: options})
				if defaults {
					if !errors.Is(err, jsonv2.ErrUnknownName) {
						t.Fatalf("construction error = %v", err)
					}
					return
				}
				if err != nil {
					t.Fatal(err)
				}
				_, err = model.Call(t.Context(), request)
				if err == nil || !errors.Is(err, jsonv2.ErrUnknownName) || requests != 0 {
					t.Fatalf("native field accepted: requests=%d err=%v", requests, err)
				}
			})
		}
	}
}
