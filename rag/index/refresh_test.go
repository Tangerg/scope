package index_test

import (
	"context"
	"encoding/json"
	"errors"
	"maps"
	"slices"
	"testing"

	"github.com/Tangerg/scope/core/document"
	"github.com/Tangerg/scope/core/embedding"
	"github.com/Tangerg/scope/core/embeddingclient"
	"github.com/Tangerg/scope/core/modeltest"
	"github.com/Tangerg/scope/core/vectorstore"
	"github.com/Tangerg/scope/core/vectorstore/inmemory"
	"github.com/Tangerg/scope/rag/index"
	ragvector "github.com/Tangerg/scope/rag/vector"
)

var errLostIndexReceipt = errors.New("simulated lost write acknowledgment")

type lostAckDestination struct {
	*inmemory.Store
	calls int
}

func (l *lostAckDestination) Upsert(ctx context.Context, batch *vectorstore.Batch) error {
	if err := l.Store.Upsert(ctx, batch); err != nil {
		return err
	}
	l.calls++
	if l.calls == 1 {
		return errLostIndexReceipt
	}
	return nil
}

func TestRefreshReusesEmbeddingsAfterMissingWriteAcknowledgment(t *testing.T) {
	var embeddings int
	model := embedding.ModelFunc(func(_ context.Context, r *embedding.Request) (*embedding.Response, error) {
		embeddings++
		return embedding.NewResponse([]*embedding.Output{{Embedding: []float64{float64(len(r.Texts[0])), 1}}}, nil)
	})
	binding := embeddingclient.Config{Model: model}
	encoder, err := ragvector.NewEncoder(ragvector.EncoderConfig{Space: "offline/refresh", Documents: binding, Queries: binding})
	if err != nil {
		t.Fatal(err)
	}
	store, err := inmemory.NewStore(t.Context(), inmemory.StoreConfig{Space: encoder.Space(), Dimensions: 2})
	if err != nil {
		t.Fatal(err)
	}
	destination := &lostAckDestination{Store: store}
	writer, err := index.NewWriter(index.WriterConfig{Encoder: encoder, Destination: destination})
	if err != nil {
		t.Fatal(err)
	}
	input := &document.Document{ID: "returns", Text: "30-day returns"}
	input.Metadata = modeltest.Metadata(t, map[string]json.RawMessage{"record": json.RawMessage(`{"b":2,"a":9007199254740993}`)})
	input.Provenance = document.NewProvenance("manual/returns", []byte(input.Text))
	config := index.RefreshConfig{Source: input.Provenance, Documents: []*document.Document{input}, ProcessingRevision: "split-v1"}
	plan, err := writer.PrepareRefresh(t.Context(), config)
	if err != nil {
		t.Fatal(err)
	}
	if receipt, lost := plan.Apply(t.Context()); !errors.Is(lost, errLostIndexReceipt) || receipt.Digest != "" {
		t.Fatalf("lost acknowledgment returned %+v, %v", receipt, lost)
	}
	receipt, err := plan.Apply(t.Context())
	if err != nil || receipt.Source != "manual/returns" || embeddings != 1 || destination.calls != 2 {
		t.Fatalf("reconciled receipt = %+v, embeddings %d writes %d, %v", receipt, embeddings, destination.calls, err)
	}
	config.Previous = &receipt
	if setErr := input.Metadata.Set("record", json.RawMessage(`{ "a":9007199254740993, "b":2 }`)); setErr != nil {
		t.Fatal(setErr)
	}
	plan, err = writer.PrepareRefresh(t.Context(), config)
	if err != nil {
		t.Fatal(err)
	}
	if previous, checkErr := plan.Apply(t.Context()); checkErr != nil || previous.Digest != receipt.Digest || embeddings != 1 || destination.calls != 2 {
		t.Fatalf("unchanged source touched the index: %+v, %v", previous, checkErr)
	}
	config.ProcessingRevision = "split-v2"
	plan, err = writer.PrepareRefresh(t.Context(), config)
	if err != nil {
		t.Fatal(err)
	}
	if current, writeErr := plan.Apply(t.Context()); writeErr != nil || current.Digest == receipt.Digest || embeddings != 2 || destination.calls != 3 {
		t.Fatalf("processing revision was unchanged: %+v, %v", current, writeErr)
	}

	wrongSource := input.Clone()
	wrongSource.ID = "warranty"
	wrongSource.Provenance = document.NewProvenance("manual/warranty", []byte(wrongSource.Text))
	missingRevision := &document.Document{ID: input.ID, Text: input.Text}
	for _, trial := range []index.RefreshConfig{
		{Source: input.Provenance, Documents: []*document.Document{input}},
		{Documents: []*document.Document{input}, ProcessingRevision: "split-v2"},
		{Source: input.Provenance, ProcessingRevision: "split-v2", Previous: &receipt},
		{Source: input.Provenance, Documents: []*document.Document{missingRevision}, ProcessingRevision: "split-v2"},
		{Source: input.Provenance, Documents: []*document.Document{input, wrongSource}, ProcessingRevision: "split-v2"},
		{Source: wrongSource.Provenance, Documents: []*document.Document{wrongSource}, ProcessingRevision: "split-v2", Previous: &receipt},
		{Source: input.Provenance, Documents: []*document.Document{input, input}, ProcessingRevision: "split-v2"},
	} {
		if _, refreshErr := writer.PrepareRefresh(t.Context(), trial); refreshErr == nil {
			t.Fatalf("invalid revision was accepted: %+v", trial)
		}
	}
	if _, writeErr := (index.Refresh{}).Apply(t.Context()); writeErr == nil {
		t.Fatal("empty write plan was accepted")
	}
	canceled, cancel := context.WithCancel(t.Context())
	cancel()
	if _, writeErr := plan.Apply(canceled); !errors.Is(writeErr, context.Canceled) {
		t.Fatalf("applying a canceled refresh: %v", writeErr)
	}
	if embeddings != 2 || destination.calls != 3 {
		t.Fatalf("invalid or canceled refresh used %d embeddings and %d writes", embeddings, destination.calls)
	}
}

type interruptedRefreshStore struct {
	*inmemory.Store
	failWrite, loseDeletion bool
}

func (i *interruptedRefreshStore) Upsert(ctx context.Context, batch *vectorstore.Batch) error {
	if i.failWrite {
		return errLostIndexReceipt
	}
	return i.Store.Upsert(ctx, batch)
}

func (i *interruptedRefreshStore) DeleteIDs(ctx context.Context, ids []string) error {
	if err := i.Store.DeleteIDs(ctx, ids); err != nil {
		return err
	}
	if i.loseDeletion {
		i.loseDeletion = false
		ids[0] = "unrelated"
		return errLostIndexReceipt
	}
	return nil
}

func TestRefreshReconcilesMembershipWithoutReembeddingUnchangedChunks(t *testing.T) {
	ctx := t.Context()
	model := new(modelCalls)
	binding := embeddingclient.Config{Model: model}
	encoder, err := ragvector.NewEncoder(ragvector.EncoderConfig{Space: "manuals", Documents: binding, Queries: binding})
	if err != nil {
		t.Fatal(err)
	}
	store, err := inmemory.NewStore(ctx, inmemory.StoreConfig{Space: encoder.Space(), Dimensions: 2})
	if err != nil {
		t.Fatal(err)
	}
	target := &interruptedRefreshStore{Store: store}
	writer, err := index.NewWriter(index.WriterConfig{Encoder: encoder, Destination: target})
	if err != nil {
		t.Fatal(err)
	}
	assertIDs := func(want ...string) {
		t.Helper()
		hits, queryErr := store.Query(ctx, &vectorstore.Query{Space: encoder.Space(), Values: []float64{1, 1}})
		if queryErr != nil {
			t.Fatal(queryErr)
		}
		var ids []string
		for _, hit := range hits.Results {
			ids = append(ids, hit.Document.ID)
		}
		slices.Sort(ids)
		if !slices.Equal(ids, want) {
			t.Fatalf("indexed IDs = %v, want %v", ids, want)
		}
	}
	if err = writer.Write(ctx, []*document.Document{sourced("unrelated", "other source")}); err != nil {
		t.Fatal(err)
	}
	root := document.NewProvenance("manual", []byte("source data"))
	chunk := func(id string) *document.Document {
		return &document.Document{ID: id, Text: id, Provenance: root}
	}
	config := index.RefreshConfig{Source: root, ProcessingRevision: "v1", Documents: []*document.Document{chunk("old"), chunk("keep")}}
	plan, err := writer.PrepareRefresh(ctx, config)
	if err != nil {
		t.Fatal(err)
	}
	prior, err := plan.Apply(ctx)
	if err != nil {
		t.Fatal(err)
	}
	config.Previous, config.Documents = &prior, []*document.Document{chunk("keep"), chunk("new")}
	appendOnly, err := index.NewWriter(index.WriterConfig{Encoder: encoder, Destination: &sink{space: encoder.Space()}})
	if err != nil {
		t.Fatal(err)
	}
	if _, err = appendOnly.PrepareRefresh(ctx, config); err == nil {
		t.Fatal("admitted replacement into an append-only destination")
	}
	corrupt := prior
	corrupt.Documents = maps.Clone(prior.Documents)
	corrupt.Documents["unrelated"] = corrupt.Documents["old"]
	config.Previous = &corrupt
	if _, err = writer.PrepareRefresh(ctx, config); err == nil {
		t.Fatal("admitted an altered receipt for deletion")
	}
	config.Previous = &prior
	if len(model.texts) != 3 {
		t.Fatalf("invalid refresh spent embeddings: %v", model.texts)
	}
	plan, err = writer.PrepareRefresh(ctx, config)
	if err != nil {
		t.Fatal(err)
	}
	target.failWrite = true
	if receipt, writeErr := plan.Apply(ctx); !errors.Is(writeErr, errLostIndexReceipt) || receipt.Digest != "" {
		t.Fatalf("failed write returned %+v, %v", receipt, writeErr)
	}
	assertIDs("keep", "old", "unrelated")
	target.failWrite, target.loseDeletion = false, true
	if receipt, deleteErr := plan.Apply(ctx); !errors.Is(deleteErr, errLostIndexReceipt) || receipt.Digest != "" {
		t.Fatalf("lost deletion acknowledgment returned %+v, %v", receipt, deleteErr)
	}
	current, err := plan.Apply(ctx)
	if err != nil || current.Digest == prior.Digest {
		t.Fatalf("retry returned %+v, %v", current, err)
	}
	assertIDs("keep", "new", "unrelated")
	config.Previous, config.Documents = &current, []*document.Document{}
	config.Source = document.NewProvenance(root.Source, nil)
	plan, err = writer.PrepareRefresh(ctx, config)
	if err != nil {
		t.Fatal(err)
	}
	empty, err := plan.Apply(ctx)
	if err != nil || len(empty.Documents) != 0 || empty.Revision != config.Source.Revision {
		t.Fatalf("removing last chunk returned %+v, %v", empty, err)
	}
	assertIDs("unrelated")
	if !slices.Equal(model.texts, []string{"other source", "old", "keep", "new"}) {
		t.Fatalf("embedded %v", model.texts)
	}
}
