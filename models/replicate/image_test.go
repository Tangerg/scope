package replicate_test

import (
	jsonv2 "encoding/json/v2"
	"fmt"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Tangerg/scope/core/image"
	"github.com/Tangerg/scope/core/invocation"
	"github.com/Tangerg/scope/core/media"
	"github.com/Tangerg/scope/core/modeltest"
	"github.com/Tangerg/scope/models/replicate"
)

func TestImageModel_Call_Mock(t *testing.T) {
	var polls atomic.Int32

	var srv *httptest.Server
	srv = modeltest.MuxServer(
		modeltest.Route{Method: "POST", Contains: "/predictions", Handle: func(w http.ResponseWriter, r *http.Request) {
			if r.Header.Get("Authorization") != "Bearer test-key" {
				t.Errorf("Authorization = %q", r.Header.Get("Authorization"))
			}
			var body struct {
				Input   map[string]any `json:"input"`
				Version string         `json:"version"`
			}
			if err := jsonv2.UnmarshalRead(r.Body, &body); err != nil {
				t.Errorf("decode request: %v", err)
			}
			if r.URL.Path != "/predictions" || r.URL.RawQuery != "" || body.Version != replicate.ModelFluxSchnell {
				t.Errorf("submission = %s version %q", r.URL.String(), body.Version)
			}
			if body.Input["prompt"] != "a serene mountain lake" || body.Input["output_format"] != "jpg" {
				t.Errorf("input = %#v", body.Input)
			}
			w.Header().Set("Content-Type", "application/json")
			w.Write([]byte(`{"id":"pred-1","status":"starting","urls":{"get":"/v1/predictions/pred-1"}}`))
		}},
		modeltest.Route{Method: "GET", Contains: "/predictions/", Handle: func(w http.ResponseWriter, r *http.Request) {
			n := polls.Add(1)
			status := "processing"
			output := "null"
			if n >= 2 {
				status = "succeeded"
				output = fmt.Sprintf(`[%q,%q]`, srv.URL+"/img-1.png", srv.URL+"/img-2.png")
			}
			w.Header().Set("Content-Type", "application/json")
			w.Write([]byte(`{"id":"pred-1","status":"` + status + `","output":` + output + `}`))
		}},
		modeltest.Route{Method: "GET", Contains: "/img-", Handle: func(w http.ResponseWriter, r *http.Request) {
			if authorization := r.Header.Get("Authorization"); authorization != "Bearer test-key" {
				t.Errorf("output download Authorization = %q", authorization)
			}
			w.Header().Set("Content-Type", "image/png")
			_, _ = w.Write([]byte("PNG"))
		}},
	)
	t.Cleanup(srv.Close)

	opts := image.Options{Model: replicate.ModelFluxSchnell}
	err := opts.Validate()
	if err != nil {
		t.Fatal(err)
	}
	opts.OutputFormat = "image/jpeg"
	m, err := replicate.NewImageModel(t.Context(), replicate.ImageModelConfig{
		APIKey:         "test-key",
		DefaultOptions: opts,
		InputSchema: replicate.ImageInputSchema{
			PromptKey: "prompt", OutputFormatKey: "output_format", OutputFormats: map[media.Type]string{"image/jpeg": "jpg"},
			OutputKind: replicate.FileOutputURIList,
		},
		BaseURL: srv.URL,
		Polling: invocation.Polling{Interval: 10 * time.Millisecond, Timeout: 5 * time.Second},
	})
	if err != nil {
		t.Fatal(err)
	}

	req, _ := image.NewRequest("a serene mountain lake")
	out, err := m.Call(t.Context(), req)
	if err != nil {
		t.Fatalf("Call: %v", err)
	}
	if len(out.Outputs) != 2 || out.First() == nil {
		t.Fatalf("outputs = %#v", out.Outputs)
	}
}
