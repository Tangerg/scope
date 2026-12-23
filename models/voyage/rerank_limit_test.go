package voyage_test

import (
	"strings"
	"testing"

	"github.com/Tangerg/scope/core/rerank"
	"github.com/Tangerg/scope/models/voyage"
)

func TestRerankRefusesMoreDocumentsThanTheDocumentedCeiling(t *testing.T) {
	t.Parallel()

	model, err := voyage.NewRerankModel(t.Context(), voyage.RerankModelConfig{
		APIKey:         "test-key",
		BaseURL:        "http://127.0.0.1:1",
		DefaultOptions: rerank.Options{Model: "rerank-2.5"},
	})
	if err != nil {
		t.Fatalf("NewRerankModel: %v", err)
	}

	documents := make([]string, voyage.MaxDocumentsPerRerankRequest+1)
	for index := range documents {
		documents[index] = "document"
	}
	request, err := rerank.NewRequest("query", documents)
	if err != nil {
		t.Fatal(err)
	}

	_, err = model.Call(t.Context(), request)
	if err == nil {
		t.Fatal("Call() = nil error, want the oversized batch refused")
	}
	if !strings.Contains(err.Error(), "at most") {
		t.Fatalf("Call() = %v, want the documented ceiling named", err)
	}
}
