package index_test

import (
	"context"
	"errors"
	"testing"

	"github.com/Tangerg/scope/core/document"
	"github.com/Tangerg/scope/core/embedding"
	"github.com/Tangerg/scope/core/embeddingclient"
	"github.com/Tangerg/scope/core/vectorstore"
	"github.com/Tangerg/scope/core/vectorstore/inmemory"
	"github.com/Tangerg/scope/rag/index"
	"github.com/Tangerg/scope/rag/vector"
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
	encoder, err := vector.NewEncoder(vector.EncoderConfig{Space: "offline/refresh", Documents: binding, Queries: binding})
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
	input.Provenance = document.NewProvenance("manual/returns", []byte(input.Text))
	config := index.RefreshConfig{Documents: []*document.Document{input}, ProcessingRevision: "split-v1"}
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

	renamed := input.Clone()
	renamed.ID = "different"
	wrongSource := input.Clone()
	wrongSource.ID = "warranty"
	wrongSource.Provenance = document.NewProvenance("manual/warranty", []byte(wrongSource.Text))
	missingRevision := &document.Document{ID: input.ID, Text: input.Text}
	for _, trial := range []index.RefreshConfig{
		{Documents: []*document.Document{input}},
		{Documents: []*document.Document{missingRevision}, ProcessingRevision: "split-v2"},
		{Documents: []*document.Document{input, wrongSource}, ProcessingRevision: "split-v2"},
		{Documents: []*document.Document{renamed}, ProcessingRevision: "split-v2", Previous: &receipt},
		{Documents: []*document.Document{input, input}, ProcessingRevision: "split-v2"},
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
