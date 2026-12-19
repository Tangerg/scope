package cache_test

import (
	"context"
	"errors"
	"fmt"
	"math"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/Tangerg/scope/core/chat"
	"github.com/Tangerg/scope/core/content"
	"github.com/Tangerg/scope/core/embedding"
	"github.com/Tangerg/scope/core/embeddingclient"
	"github.com/Tangerg/scope/core/invocation"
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
	newModel := func(scope, revision string, encoderRevision vectorstore.SpaceID, minimum float64) *cache.Model {
		t.Helper()
		encoder := embedding.ModelFunc(func(_ context.Context, request *embedding.Request) (*embedding.Response, error) {
			coordinates := []float64{1, 1}
			if strings.Contains(request.Texts[0], "shipping") != (encoderRevision == "second") {
				coordinates = []float64{-1, 1}
			}
			return embedding.NewResponse([]*embedding.Output{{Embedding: coordinates}}, nil)
		})
		value, err := cache.New(cache.Config{
			Model: model, Index: index, Embedding: embeddingclient.Config{Model: encoder},
			EmbeddingSpace: encoderRevision,
			SharingScope:   scope, Binding: "fixture-chat", PolicyRevision: "faq", EvidenceRevision: revision,
			MinimumSimilarity: minimum, TTL: time.Minute, Admit: func(*chat.Request) bool { return true },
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
		{newModel("a", "1", "first", .9), "Refund policy?", "public", false},
		{newModel("a", "1", "first", .9), "Can I return an order?", "public", true},
		{newModel("a", "1", "first", .9), "shipping status?", "public", false},
		{newModel("b", "1", "first", .9), "Can I return an order?", "public", false},
		{newModel("a", "2", "first", .9), "Can I return an order?", "public", false},
		{newModel("a", "1", "first", .9), "Can I return an order?", "different prompt", false},
		{newModel("a", "1", "second", 1), "shipping status?", "public", false},
		{newModel("a", "1", "second", 1), "shipping status?", "public", true},
	} {
		request, err := chat.NewRequest(chat.NewSystemMessage(trial.rules), chat.NewUserMessage(chat.NewTextPart(trial.query)))
		if err != nil {
			t.Fatal(err)
		}
		response, err := trial.model.Call(t.Context(), request)
		if err != nil {
			t.Fatal(err)
		}
		hit := response.Metadata.Extra.Has(cache.HitKey)
		if hit != trial.hit || hit && (response.Metadata.ID != "" || response.Metadata.Usage.TotalTokens() != 0) {
			t.Fatalf("response for %q had hit=%t: %+v", trial.query, hit, response.Metadata)
		}
	}
	if generations != 6 {
		t.Fatalf("generation count = %d", generations)
	}
}

func TestSemanticCacheBypassesInvocationBoundContent(t *testing.T) {
	for _, kind := range []string{"prompt metadata", "prompt part metadata", "cited prompt", "provider options", "response metadata", "response part metadata"} {
		t.Run(kind, func(t *testing.T) {
			request, err := chat.NewRequest(chat.NewUserMessage(chat.NewTextPart("same question")))
			if err != nil {
				t.Fatal(err)
			}
			reply := chat.NewAssistantMessage(chat.NewTextPart("same answer"))
			switch kind {
			case "prompt metadata":
				err = request.Messages[0].Metadata.Set("provider/context", "file-a")
			case "prompt part metadata":
				err = request.Messages[0].Parts[0].Metadata.Set("provider/content", "file-a")
			case "cited prompt":
				request.Messages[0].Parts[0].Citations = []content.Citation{{Source: content.CitationSource{Kind: content.CitationSourceReference, Value: "file-a"}}}
			case "provider options":
				err = request.Options.Extensions.Set("provider/generation", map[string]string{"previous_response_id": "prior"})
			case "response metadata":
				err = reply.Metadata.Set("provider/server_tools", []string{"search"})
			case "response part metadata":
				err = reply.Parts[0].Metadata.Set("provider/part_state", map[string]string{"signature": "first"})
			}
			if err != nil {
				t.Fatal(err)
			}
			calls, embeddings := 0, 0
			index, err := cache.NewMemory(2)
			if err != nil {
				t.Fatal(err)
			}
			model, err := cache.New(cache.Config{
				Model: chat.ModelFunc(func(context.Context, *chat.Request) (*chat.Response, error) {
					calls++
					return chat.NewResponse(&chat.Output{Message: &reply, FinishReason: chat.FinishReasonStop}, &chat.ResponseMetadata{ID: fmt.Sprint(calls)})
				}),
				Embedding: embeddingclient.Config{Model: embedding.ModelFunc(func(context.Context, *embedding.Request) (*embedding.Response, error) {
					embeddings++
					return embedding.NewResponse([]*embedding.Output{{Embedding: []float64{1}}}, nil)
				})},
				Index: index, EmbeddingSpace: "encoder", SharingScope: "shared", Binding: "chat",
				PolicyRevision: "faq", EvidenceRevision: "1", MinimumSimilarity: .9, TTL: time.Minute, Admit: func(*chat.Request) bool { return true },
			})
			if err != nil {
				t.Fatal(err)
			}
			for i := 1; i <= 2; i++ {
				response, callErr := model.Call(t.Context(), request)
				if callErr != nil || response.Metadata.ID != fmt.Sprint(i) {
					t.Fatalf("call %d returned %+v, %v", i, response, callErr)
				}
			}
			if !strings.HasPrefix(kind, "response") && embeddings != 0 {
				t.Fatalf("sent invocation-bound input for embedding %d times", embeddings)
			}
		})
	}
}

func TestCacheRejectsInvalidEmbeddingEvidenceAndSkipsExpiredEntries(t *testing.T) {
	index, err := cache.NewMemory(1)
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now()
	entry := cache.Entry{Scope: "scope", Vector: []float64{4, 0}, Text: []string{"Answer"}, ExpiresAt: now.Add(time.Minute)}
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

func TestFailureEvidenceSpansEmbeddingAndGeneration(t *testing.T) {
	cause := errors.New("provider rejected its own request")
	rejected := &invocation.Failure{Kind: invocation.FailureNotExecuted, Cause: cause}
	failed := &invocation.Failure{Kind: invocation.FailureFailed, Cause: cause}
	observed := &chat.Response{Output: &chat.Output{Message: new(chat.NewAssistantMessage(chat.NewTextPart("observed"))), FinishReason: chat.FinishReasonStop}}
	for _, sample := range []struct {
		name        string
		admit       bool
		vector      []float64
		embedErr    error
		generated   *chat.Response
		generateErr error
		want        invocation.FailureKind
		wantCalls   int
	}{
		{name: "embedding rejected before dispatch", admit: true, embedErr: rejected, want: invocation.FailureNotExecuted},
		{name: "embedding failed after dispatch", admit: true, embedErr: failed, want: invocation.FailureFailed},
		{name: "embedding outcome unknown", admit: true, embedErr: cause, want: invocation.FailureUnknown},
		{name: "index rejects a zero direction", admit: true, vector: []float64{0, 0}, want: invocation.FailureFailed},
		{name: "generation rejected after embedding", admit: true, vector: []float64{1, 0}, generateErr: rejected, want: invocation.FailureFailed, wantCalls: 1},
		{name: "generation rejected on bypass", generateErr: rejected, want: invocation.FailureNotExecuted, wantCalls: 1},
		{name: "empty generation on miss", admit: true, vector: []float64{1, 0}, want: invocation.FailureFailed, wantCalls: 1},
		{name: "empty generation on bypass", want: invocation.FailureFailed, wantCalls: 1},
		{name: "output contradicts rejection on miss", admit: true, vector: []float64{1, 0}, generated: observed, generateErr: rejected, want: invocation.FailureUnknown, wantCalls: 1},
		{name: "output contradicts rejection on bypass", generated: observed, generateErr: rejected, want: invocation.FailureUnknown, wantCalls: 1},
	} {
		t.Run(sample.name, func(t *testing.T) {
			index, err := cache.NewMemory(1)
			if err != nil {
				t.Fatal(err)
			}
			encodings, generations := 0, 0
			model, err := cache.New(cache.Config{
				Model: chat.ModelFunc(func(context.Context, *chat.Request) (*chat.Response, error) {
					generations++
					return sample.generated, sample.generateErr
				}),
				Embedding: embeddingclient.Config{Model: embedding.ModelFunc(func(context.Context, *embedding.Request) (*embedding.Response, error) {
					encodings++
					if sample.embedErr != nil {
						return nil, sample.embedErr
					}
					return embedding.NewResponse([]*embedding.Output{{Embedding: sample.vector}}, nil)
				})},
				Index: index, EmbeddingSpace: "test", SharingScope: "test", Binding: "chat",
				PolicyRevision: "one", EvidenceRevision: "one", MinimumSimilarity: .9, TTL: time.Minute,
				Admit: func(*chat.Request) bool { return sample.admit },
			})
			if err != nil {
				t.Fatal(err)
			}
			req := &chat.Request{Messages: []chat.Message{chat.NewUserMessage(chat.NewTextPart("question"))}}
			response, err := model.Call(t.Context(), req)
			wantEncodings := 0
			if sample.admit {
				wantEncodings = 1
			}
			if response != sample.generated || invocation.ClassifyFailure(err) != sample.want || encodings != wantEncodings || generations != sample.wantCalls {
				t.Fatalf("embedding calls=%d, generation calls=%d, response=%v, failure=%q (%v)", encodings, generations, response, invocation.ClassifyFailure(err), err)
			}
			if (sample.embedErr != nil || sample.generateErr != nil) && !errors.Is(err, cause) {
				t.Fatalf("provider error lost: %v", err)
			}
			if generations == 1 && sample.generateErr == nil && !errors.Is(err, chat.ErrInvalidResponse) {
				t.Fatalf("invalid generation returned %v", err)
			}
		})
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
	now := time.Now()
	entry := cache.Entry{Scope: "original", Vector: []float64{4, 0}, Text: []string{"Answer"}, ExpiresAt: now.Add(time.Minute)}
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

func TestMemoryRequiresCapacity(t *testing.T) {
	var store cache.Memory
	entry := cache.Entry{Scope: "scope", Text: []string{"answer"}, Vector: []float64{1}, ExpiresAt: time.Unix(10, 0)}
	if err := store.Put(t.Context(), entry); err == nil {
		t.Fatal("uninitialized memory accepted an entry")
	}
	if _, _, _, err := store.Nearest(t.Context(), "scope", entry.Vector, time.Unix(0, 0)); err == nil {
		t.Fatal("uninitialized memory reported a miss")
	}
}

func TestMemoryEvictsInGlobalOrderAndBreaksTiesWithinScope(t *testing.T) {
	store, err := cache.NewMemory(3)
	if err != nil {
		t.Fatal(err)
	}
	now := time.Unix(1234, 0)
	put := func(scope, answer string, values ...float64) {
		t.Helper()
		entry := cache.Entry{Scope: scope, Vector: values, Text: []string{answer}, ExpiresAt: now.Add(time.Minute)}
		if err := store.Put(t.Context(), entry); err != nil {
			t.Fatal(err)
		}
		entry.Text[0] = "changed"
		entry.Vector[0] = 0
	}
	lookup := func(scope, want string, query ...float64) {
		t.Helper()
		got, score, found, err := store.Nearest(t.Context(), scope, query, now)
		if err != nil || found != (want != "") {
			t.Fatalf("%s: found=%v err=%v", scope, found, err)
		}
		if !found {
			return
		}
		if got.Scope != scope || got.Text[0] != want || score != 1 {
			t.Fatalf("%s: got %q at %.17g, want %q at 1", scope, got.Text, score, want)
		}
		got.Text[0] = "changed"
		got.Vector[0] = 0
	}
	put("a", "first", 1, 1)
	put("b", "second", 1)
	put("a", "third", math.MaxFloat64, math.MaxFloat64)
	lookup("a", "third", 2, 2)
	put("c", "fourth", 1, 1, 1)
	lookup("a", "third", math.SmallestNonzeroFloat64, math.SmallestNonzeroFloat64)
	lookup("b", "second", 1)
	put("a", "fifth", 4, 4)
	lookup("b", "", 1)
	lookup("a", "fifth", 1, 1)
	put("b", "sixth", 3, 3)
	lookup("b", "sixth", 1, 1)
	lookup("a", "fifth", 1, 1)
	put("c", "seventh", 4, 4, 4)
	lookup("c", "seventh", 1, 1, 1)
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
			entry := cache.Entry{Vector: []float64{1, 2, 3, 4, 5, 6, 7, 8}, Text: []string{"answer"}, ExpiresAt: now.Add(time.Hour)}
			scopes := make([]string, n)
			for i := range scopes {
				scopes[i] = strconv.Itoa(i)
			}
			for i := range capacity {
				entry.Scope = scopes[i%n]
				if err := store.Put(b.Context(), entry); err != nil {
					b.Fatal(err)
				}
			}
			b.Run("nearest", func(b *testing.B) {
				query := []float64{8, 7, 6, 5, 4, 3, 2, 1}
				for b.Loop() {
					if _, _, ok, err := store.Nearest(b.Context(), entry.Scope, query, now); !ok || err != nil {
						b.Fatal(err)
					}
				}
			})
			b.Run("exact", func(b *testing.B) {
				for b.Loop() {
					if _, _, ok, err := store.Nearest(b.Context(), entry.Scope, entry.Vector, now); !ok || err != nil {
						b.Fatal(err)
					}
				}
			})
			b.Run("write", func(b *testing.B) {
				i := 0
				for b.Loop() {
					entry.Scope = scopes[i%n]
					i++
					if err := store.Put(b.Context(), entry); err != nil {
						b.Fatal(err)
					}
				}
			})
		})
	}
}
