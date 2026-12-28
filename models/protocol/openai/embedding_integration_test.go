//go:build integration

package openai_test

import (
	"context"
	"testing"
	"time"

	"github.com/Tangerg/scope/core/embedding"
	"github.com/Tangerg/scope/core/modeltest"
	openaiprotocol "github.com/Tangerg/scope/models/protocol/openai"
)

func integrationEmbeddingModel(t *testing.T) *openaiprotocol.EmbeddingModel {
	t.Helper()
	key := modeltest.RequireKey(t, "openai")
	modelID, _ := modeltest.LookupEnv("SCOPE_TEST_OPENAI_EMBEDDING_MODEL")
	if modelID == "" {
		modelID = "text-embedding-3-small"
	}
	opts := embedding.Options{Model: modelID}
	err := opts.Validate()
	if err != nil {
		t.Fatal(err)
	}
	m, err := openaiprotocol.NewEmbeddingModel(t.Context(), openaiprotocol.EmbeddingModelConfig{
		Provider:       "openai",
		APIKey:         key,
		DefaultOptions: opts,
	})
	if err != nil {
		t.Fatal(err)
	}
	return m
}

func TestEmbeddingModel_Call_Integration(t *testing.T) {
	m := integrationEmbeddingModel(t)
	req, err := embedding.NewRequest([]string{"the quick brown fox", "jumps over the lazy dog"})
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()

	resp, err := m.Call(ctx, req)
	if err != nil {
		t.Fatalf("Call: %v", err)
	}
	if len(resp.Outputs) != 2 {
		t.Fatalf("got %d results; want 2", len(resp.Outputs))
	}
	for i, r := range resp.Outputs {
		if len(r.Embedding) == 0 {
			t.Errorf("result %d has empty embedding", i)
		}
	}
}
