package cache_test

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/Tangerg/scope/core/chat"
	"github.com/Tangerg/scope/core/embedding"
	"github.com/Tangerg/scope/core/embeddingclient"
	"github.com/Tangerg/scope/core/vectorstore"
	"github.com/Tangerg/scope/rag/cache"
)

func TestSemanticCacheScopingAndLowSimilarityMiss(t *testing.T) {
	index, err := cache.NewMemory(8)
	if err != nil {
		t.Fatal(err)
	}
	generations := 0
	model := chat.ModelFunc(func(_ context.Context, request *chat.Request) (*chat.Response, error) {
		generations++
		return chat.NewResponse(&chat.Output{
			Message:      new(chat.NewAssistantMessage(chat.NewTextPart(request.Messages[len(request.Messages)-1].Text()))),
			FinishReason: chat.FinishReasonStop,
		}, &chat.ResponseMetadata{ID: fmt.Sprint(generations), Usage: &chat.Usage{InputTokens: 4}})
	})
	newModel := func(scope, revision string, encoderRevision vectorstore.SpaceID) *cache.Model {
		t.Helper()
		encoder := embedding.ModelFunc(func(_ context.Context, request *embedding.Request) (*embedding.Response, error) {
			coordinates := []float64{1, 0}
			if strings.Contains(request.Texts[0], "shipping") != (encoderRevision == "second") {
				coordinates = []float64{0, 1}
			}
			return embedding.NewResponse([]*embedding.Output{{Embedding: coordinates}}, nil)
		})
		value, err := cache.New(cache.Config{
			Model: model, Index: index, Embedding: embeddingclient.Config{Model: encoder},
			EmbeddingSpace: encoderRevision,
			SharingScope:   scope, Binding: "fixture-chat", PolicyRevision: "faq", EvidenceRevision: revision,
			MinimumSimilarity: .9, TTL: time.Minute, Admit: func(*chat.Request) bool { return true },
		})
		if err != nil {
			t.Fatal(err)
		}
		return value
	}
	for _, trial := range []struct {
		model        *cache.Model
		query, rules string
		hit          bool
	}{
		{newModel("a", "1", "first"), "Refund policy?", "public", false},
		{newModel("a", "1", "first"), "Can I return an order?", "public", true},
		{newModel("a", "1", "first"), "shipping status?", "public", false},
		{newModel("b", "1", "first"), "Can I return an order?", "public", false},
		{newModel("a", "2", "first"), "Can I return an order?", "public", false},
		{newModel("a", "1", "first"), "Can I return an order?", "different prompt", false},
		{newModel("a", "1", "second"), "shipping status?", "public", false},
		{newModel("a", "1", "second"), "shipping status?", "public", true},
	} {
		request, err := chat.NewRequest(chat.NewSystemMessage(trial.rules), chat.NewUserMessage(chat.NewTextPart(trial.query)))
		if err != nil {
			t.Fatal(err)
		}
		response, err := trial.model.Call(t.Context(), request)
		if err != nil {
			t.Fatal(err)
		}
		_, hit := response.Metadata.Extra[cache.HitKey]
		if hit != trial.hit || hit && (response.Metadata.ID != "" || response.Metadata.Usage.TotalTokens() != 0) {
			t.Fatalf("response for %q had hit=%t: %+v", trial.query, hit, response.Metadata)
		}
	}
	if generations != 6 {
		t.Fatalf("generation count = %d", generations)
	}
}

func TestCacheRejectsInvalidEmbeddingEvidenceAndSkipsExpiredEntries(t *testing.T) {
	index, err := cache.NewMemory(1)
	if err != nil {
		t.Fatal(err)
	}
	response, err := chat.NewResponse(&chat.Output{Message: new(chat.NewAssistantMessage(chat.NewTextPart("Answer"))), FinishReason: chat.FinishReasonStop}, nil)
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now()
	entry := cache.Entry{Scope: "scope", Vector: []float64{4, 0}, Response: response, ExpiresAt: now.Add(time.Minute)}
	canceled, cancel := context.WithCancel(t.Context())
	cancel()
	if _, _, _, err := index.Nearest(canceled, "scope", entry.Vector, now); !errors.Is(err, context.Canceled) {
		t.Fatalf("empty index hid cancellation: %v", err)
	}
	if err := index.Put(t.Context(), entry); err != nil {
		t.Fatal(err)
	}
	if _, _, found, err := index.Nearest(t.Context(), "scope", []float64{0, 0}, now); found || err == nil {
		t.Fatalf("zero embedding was accepted: %v", err)
	}
	if _, _, found, err := index.Nearest(t.Context(), "scope", []float64{4}, now); found || err == nil {
		t.Fatalf("changed embedding dimensions were accepted: %v", err)
	}
	if _, _, found, err := index.Nearest(t.Context(), "scope", []float64{4, 0}, entry.ExpiresAt); found || err != nil {
		t.Fatalf("expired entry remained visible: %v", err)
	}
	if _, _, _, findErr := index.Nearest(canceled, "scope", entry.Vector, now); !errors.Is(findErr, context.Canceled) {
		t.Fatal(findErr)
	}
	entry.Scope = ""
	if err := index.Put(t.Context(), entry); err == nil {
		t.Fatal("unscoped cache entry admitted")
	}
}

func TestMemoryCacheCapacityAndEmbeddingSpace(t *testing.T) {
	if _, configErr := cache.NewMemory(0); configErr == nil {
		t.Fatal("zero capacity was accepted")
	}
	index, err := cache.NewMemory(1)
	if err != nil {
		t.Fatal(err)
	}
	response, err := chat.NewResponse(&chat.Output{Message: new(chat.NewAssistantMessage(chat.NewTextPart("Answer"))), FinishReason: chat.FinishReasonStop}, nil)
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now()
	entry := cache.Entry{Scope: "original", Vector: []float64{4, 0}, Response: response, ExpiresAt: now.Add(time.Minute)}
	canceled, cancel := context.WithCancel(t.Context())
	cancel()
	if putErr := index.Put(canceled, entry); !errors.Is(putErr, context.Canceled) {
		t.Fatalf("canceled write: %v", putErr)
	}
	if putErr := index.Put(t.Context(), entry); putErr != nil {
		t.Fatal(putErr)
	}
	entry.Vector = []float64{4}
	if putErr := index.Put(t.Context(), entry); putErr == nil {
		t.Fatal("changed embedding dimension was accepted in the same scope")
	}
	entry.Scope = "replacement"
	if putErr := index.Put(t.Context(), entry); putErr != nil {
		t.Fatal(putErr)
	}
	if _, _, found, findErr := index.Nearest(t.Context(), "original", []float64{4, 0}, now); found || findErr != nil {
		t.Fatalf("evicted entry is visible: %t, %v", found, findErr)
	}
	if _, score, found, findErr := index.Nearest(t.Context(), "replacement", entry.Vector, now); !found || score != 1 || findErr != nil {
		t.Fatalf("replacement = %g, %t, %v", score, found, findErr)
	}
}
