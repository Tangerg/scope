package cohere_test

import (
	"errors"
	"net/http"
	"testing"

	"github.com/Tangerg/scope/core/modeltest"
	"github.com/Tangerg/scope/core/rerank"
	"github.com/Tangerg/scope/models/cohere"
)

func TestRerankRequiresNativeIndexAndScore(t *testing.T) {
	const complete = `{"results":[{"index":0,"relevance_score":0}]}`
	for _, body := range []string{`{}`, `{"results":null}`, `{"results":[]}`, `{"results":[null]}`, `{"results":[{}]}`, `{"results":[{"index":null,"relevance_score":0}]}`, `{"results":[{"index":0,"relevance_score":null}]}`, complete} {
		t.Run(body, func(t *testing.T) {
			server := modeltest.JSONServer(http.StatusOK, body)
			defer server.Close()
			model, err := cohere.NewRerankModel(t.Context(), cohere.RerankModelConfig{APIKey: "test", BaseURL: server.URL, DefaultOptions: rerank.Options{Model: "test"}})
			if err != nil {
				t.Fatal(err)
			}
			request, err := rerank.NewRequest("query", []string{"document"})
			if err != nil {
				t.Fatal(err)
			}
			response, err := model.Call(t.Context(), request)
			if body != complete {
				if !errors.Is(err, rerank.ErrInvalidResponse) {
					t.Fatalf("response=%v error=%v", response, err)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			if len(response.Results) != 1 || response.Results[0].Index != 0 || response.Results[0].Score != 0 {
				t.Fatalf("results=%v", response.Results)
			}
			if response.Metadata.Usage != nil {
				t.Fatalf("invented usage=%v", response.Metadata.Usage)
			}
		})
	}
}
