package cache_test

import (
	"context"
	"fmt"
	"math"
	"strconv"
	"testing"
	"time"

	"github.com/Tangerg/scope/core/chat"
	"github.com/Tangerg/scope/core/embedding"
	"github.com/Tangerg/scope/core/embeddingclient"
	"github.com/Tangerg/scope/rag/cache"
)

// Include public construction on each operation. BenchmarkScopedMemory
// measures repeated lookups and inserts with admitted values.
func BenchmarkEmbeddingMemory(b *testing.B) {
	for _, dim := range []int{384, 1536} {
		b.Run(fmt.Sprintf("dim_%d", dim), func(b *testing.B) {
			store, err := cache.NewMemory(64)
			if err != nil {
				b.Fatal(err)
			}
			now := time.Unix(1000, 0)
			query := make([]float64, dim)
			for i := range query {
				query[i] = math.Cos(float64(i)) * .05
			}
			expires := now.Add(time.Hour)
			if err := store.Put(b.Context(), mustDirection(b, query...), mustEntry(b, "faq", expires, "answer")); err != nil {
				b.Fatal(err)
			}
			b.Run("hit", func(b *testing.B) {
				for b.Loop() {
					got, score, ok, err := store.Nearest(b.Context(), "faq", mustDirection(b, query...), now)
					if !ok || err != nil || score != 1 || got.Model() != "model" {
						b.Fatal(ok, score, err)
					}
				}
			})
			b.Run("cold", func(b *testing.B) {
				for b.Loop() {
					_, _, ok, err := store.Nearest(b.Context(), "cold", mustDirection(b, query...), now)
					if ok || err != nil {
						b.Fatal(ok, err)
					}
				}
			})
			b.Run("put", func(b *testing.B) {
				for b.Loop() {
					if err := store.Put(b.Context(), mustDirection(b, query...), mustEntry(b, "faq", expires, "answer")); err != nil {
						b.Fatal(err)
					}
				}
			})
		})
	}
}

func BenchmarkSemanticCall(b *testing.B) {
	for _, trial := range []string{"hit", "below_threshold"} {
		b.Run(trial, func(b *testing.B) {
			store, err := cache.NewMemory(1)
			if err != nil {
				b.Fatal(err)
			}
			query := make([]float64, 1536)
			next := make([]float64, len(query))
			for i := range query {
				query[i] = float64(i+1) / 100
				next[i] = -query[i]
			}
			model, err := cache.New(cache.Config{
				Model: chat.ModelFunc(func(context.Context, *chat.Request) (*chat.Response, error) {
					message := chat.NewAssistantMessage(chat.NewTextPart("answer"))
					return chat.NewResponse(&chat.Output{Message: &message, FinishReason: chat.FinishReasonStop}, &chat.ResponseMetadata{Model: "model"})
				}),
				Embedding: embeddingclient.Config{Model: embedding.ModelFunc(func(context.Context, *embedding.Request) (*embedding.Response, error) {
					if trial == "below_threshold" {
						query, next = next, query
					}
					return embedding.NewResponse([]*embedding.Output{{Embedding: query}}, nil)
				})},
				Index: store, EmbeddingSpace: "space", SharingScope: "scope", Binding: "faq",
				PolicyRevision: "revision", EvidenceRevision: "source", Admit: func(*chat.Request) bool { return true },
				MinimumSimilarity: 1, TTL: time.Hour,
			})
			if err != nil {
				b.Fatal(err)
			}
			request, err := chat.NewRequest(chat.NewSystemMessage("Reply with one sentence."), chat.NewUserMessage(chat.NewTextPart("Who is eligible?")))
			if err != nil {
				b.Fatal(err)
			}
			if _, err = model.Call(b.Context(), request); err != nil {
				b.Fatal(err)
			}
			for b.Loop() {
				response, callErr := model.Call(b.Context(), request)
				if callErr != nil || response.Metadata.Extra.Has(cache.HitKey) != (trial == "hit") {
					b.Fatal(callErr)
				}
			}
		})
	}
}

func BenchmarkScopedMemory(b *testing.B) {
	const capacity = 4096
	for _, n := range []int{1, 256} {
		b.Run(fmt.Sprintf("scopes_%d", n), func(b *testing.B) {
			store, err := cache.NewMemory(capacity)
			if err != nil {
				b.Fatal(err)
			}
			now := time.Unix(1000, 0)
			direction := mustDirection(b, 1, 2, 3, 4, 5, 6, 7, 8)
			entries := make([]cache.Entry, n)
			for i := range entries {
				entries[i] = mustEntry(b, strconv.Itoa(i), now.Add(time.Hour), "answer")
			}
			for i := range capacity {
				entry := entries[i%n]
				if err := store.Put(b.Context(), direction, entry); err != nil {
					b.Fatal(err)
				}
			}
			b.Run("nearest", func(b *testing.B) {
				query := mustDirection(b, 8, 7, 6, 5, 4, 3, 2, 1)
				for b.Loop() {
					if _, _, ok, err := store.Nearest(b.Context(), entries[0].Scope(), query, now); !ok || err != nil {
						b.Fatal(err)
					}
				}
			})
			b.Run("exact", func(b *testing.B) {
				for b.Loop() {
					if _, _, ok, err := store.Nearest(b.Context(), entries[0].Scope(), direction, now); !ok || err != nil {
						b.Fatal(err)
					}
				}
			})
			b.Run("write", func(b *testing.B) {
				i := 0
				for b.Loop() {
					entry := entries[i%n]
					i++
					if err := store.Put(b.Context(), direction, entry); err != nil {
						b.Fatal(err)
					}
				}
			})
		})
	}
}
