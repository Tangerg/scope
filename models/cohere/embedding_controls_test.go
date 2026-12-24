package cohere_test

import (
	"encoding/json"
	jsonv2 "encoding/json/v2"
	"fmt"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"

	"github.com/Tangerg/scope/core/embedding"
	"github.com/Tangerg/scope/models/cohere"
)

func TestEmbeddingRequestControlsReplaceTheDefaults(t *testing.T) {
	var calls atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		calls.Add(1)
		var body struct {
			InputType string  `json:"input_type"`
			Truncate  *string `json:"truncate"`
		}
		if err := jsonv2.UnmarshalRead(request.Body, &body); err != nil {
			t.Error(err)
		}
		if body.InputType != "search_query" || body.Truncate != nil {
			t.Errorf("wire controls=%#v", body)
		}
		writer.Header().Set("Content-Type", "application/json")
		_, _ = fmt.Fprint(writer, `{"embeddings":{"float":[[1,2]]}}`)
	}))
	defer server.Close()
	options := embedding.Options{Model: "embed-v4.0"}
	if err := options.Extensions.Set(cohere.EmbeddingRequestExtensionKey, json.RawMessage(`{"input_type":"search_document","truncate":"END"}`)); err != nil {
		t.Fatal(err)
	}
	model, err := cohere.NewEmbeddingModel(t.Context(), cohere.EmbeddingModelConfig{APIKey: "test", BaseURL: server.URL, DefaultOptions: options})
	if err != nil {
		t.Fatal(err)
	}
	request := &embedding.Request{Texts: []string{"query"}}
	if err := request.Options.Extensions.Set(cohere.EmbeddingRequestExtensionKey, json.RawMessage(`{"input_type":"search_query","truncate":null}`)); err != nil {
		t.Fatal(err)
	}
	if _, err := model.Call(t.Context(), request); err != nil || calls.Load() != 1 {
		t.Fatalf("error=%v requests=%d", err, calls.Load())
	}
}
