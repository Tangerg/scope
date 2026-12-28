package openai_test

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"

	"github.com/Tangerg/scope/core/embedding"
	openaiprotocol "github.com/Tangerg/scope/models/protocol/openai"
)

func TestEmbeddingHonorsTransportRetryCount(t *testing.T) {
	for _, retries := range []int{0, 1} {
		t.Run(fmt.Sprint(retries), func(t *testing.T) {
			var calls atomic.Int32
			endpoint := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				calls.Add(1)
				w.Header().Set("retry-after-ms", "1")
				w.WriteHeader(http.StatusServiceUnavailable)
			}))
			defer endpoint.Close()
			model, err := openaiprotocol.NewEmbeddingModel(t.Context(), openaiprotocol.EmbeddingModelConfig{Provider: openaiprotocol.Provider, APIKey: "test", BaseURL: endpoint.URL, DefaultOptions: embedding.Options{Model: "model"}, MaxRetries: &retries})
			if err != nil {
				t.Fatal(err)
			}
			_, err = model.Call(t.Context(), &embedding.Request{Texts: []string{"test"}})
			if err == nil || int(calls.Load()) != 1+retries {
				t.Fatalf("call returned %v after %d requests, want failure after %d", err, calls.Load(), 1+retries)
			}
		})
	}
}
