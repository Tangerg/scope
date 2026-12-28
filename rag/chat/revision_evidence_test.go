package chat_test

import (
	"context"
	jsonv2 "encoding/json/v2"
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/Tangerg/scope/core/chat"
	"github.com/Tangerg/scope/core/document"
	"github.com/Tangerg/scope/core/rerank"
	"github.com/Tangerg/scope/rag"
	ragchat "github.com/Tangerg/scope/rag/chat"
	ragrerank "github.com/Tangerg/scope/rag/rerank"
)

func TestSelectedPromptMarkersResolveBackToExactSourceBytes(t *testing.T) {
	library := make(revisionLibrary)
	old := library.save("manual", "before the edit")
	current := library.save("manual", "after the edit")
	other := library.save("guide", "another source")
	large := library.save("long", strings.Repeat("excluded ", 96))
	local := &document.Document{ID: "scratch", Text: "temporary note", Provenance: (*document.Provenance)(nil).Split("scratch", 0, 1)}
	ranked := []string{large.Text, current.Text, other.Text, old.Text, local.Text}
	preparer := newRevisionPreparer(t, ranked,
		rag.Candidates{candidate(old, .2), candidate(current, .6), candidate(old, .9), candidate(other, .3), candidate(large, .8), candidate(local, .7)},
		rag.Candidates{candidate(current), candidate(other)},
	)

	input := &chat.Request{Messages: []chat.Message{chat.NewUserMessage(chat.NewTextPart("what changed?"))}}
	prepared, err := preparer.Prepare(t.Context(), input)
	if err != nil {
		t.Fatal(err)
	}
	const answer = "The current manual changed [1]. A second supposed source [9]."
	response, err := prepared.Call(t.Context(), chat.ModelFunc(func(_ context.Context, request *chat.Request) (*chat.Response, error) {
		if evidenceErr := checkRevisionPrompt(request.Messages[0].Text(), "what changed?", ranked[1:]); evidenceErr != nil {
			return nil, evidenceErr
		}
		request.Messages[0] = chat.NewUserMessage(chat.NewTextPart("changed by the model"))
		return chat.NewResponse(new(chat.NewAssistantMessage(chat.NewTextPart(answer))), chat.FinishReasonStop, nil)
	}))
	if err != nil || response.Text() != answer {
		t.Fatalf("response=%v err=%v", response, err)
	}
	_, err = prepared.Call(t.Context(), chat.ModelFunc(func(_ context.Context, request *chat.Request) (*chat.Response, error) {
		if !strings.Contains(request.Messages[0].Text(), "what changed?") {
			return nil, errors.New("previous model rewrote the prompt")
		}
		return chat.NewResponse(new(chat.NewAssistantMessage(chat.NewTextPart("same evidence"))), chat.FinishReasonStop, nil)
	}))
	if err != nil {
		t.Fatal(err)
	}

	retrieval := prepared.Retrieval()
	if retrieval.Citations.Len() != 4 || len(retrieval.Candidates) != 5 || retrieval.Candidates[0].Document.Text != large.Text {
		t.Fatalf("ranked=%d admitted=%d", len(retrieval.Candidates), retrieval.Citations.Len())
	}
	for i, want := range []*document.Document{current, other, old} {
		library.checkCitation(t, retrieval.Citations, rag.CitationMarker(i), want)
	}
	if found, resolveErr := retrieval.Citations.Resolve("[4]"); found != nil || !errors.Is(resolveErr, document.ErrUnversionedSource) {
		t.Fatalf("temporary note became a verifiable reference: %v, %v", found, resolveErr)
	}
	for _, marker := range []string{"[9]", "[05]", "[+1]", " [1]", "[0]", "[9999999999999999999999999]", "[]"} {
		if found, resolveErr := retrieval.Citations.Resolve(marker); found != nil || !errors.Is(resolveErr, rag.ErrUnknownCitation) {
			t.Fatalf("invented marker=%q doc=%v err=%v", marker, found, resolveErr)
		}
	}
	if retrieval.Citations.Len() != 4 || input.Messages[0].Text() != "what changed?" {
		t.Fatal("model output changed source selection or input")
	}
}

type sourceRevision struct{ source, revision string }

// revisionLibrary keeps the bytes of every revision that a document quotes.
type revisionLibrary map[sourceRevision][]byte

func (r revisionLibrary) save(source, excerpt string) *document.Document {
	raw := []byte("prefix:" + excerpt + ":suffix")
	provenance := document.NewProvenance(source, raw)
	provenance.Bytes = &document.ByteRange{Start: 7, End: int64(7 + len(excerpt))}
	r[sourceRevision{source, provenance.Revision}] = raw
	return &document.Document{ID: "row-1", Text: excerpt, Provenance: provenance}
}

func (r revisionLibrary) checkCitation(t *testing.T, citations rag.Citations, marker string, want *document.Document) {
	t.Helper()
	got, err := citations.Resolve(marker)
	if err != nil {
		t.Fatal(err)
	}
	source := got.Provenance
	raw, ok := r[sourceRevision{source.Source, source.Revision}]
	if !ok || source.Bytes == nil || got.ID != want.ID || source.Source != want.Provenance.Source || source.Revision != want.Provenance.Revision || string(raw[source.Bytes.Start:source.Bytes.End]) != got.Text || got.Text != want.Text {
		t.Fatalf("incorrect revision for marker %s: %+v", marker, got)
	}
	got.Provenance.Revision = "caller-edited"
	got.Text = "changed"
	again, err := citations.Resolve(marker)
	if err != nil || again.Provenance.Revision != want.Provenance.Revision || again.Text != want.Text {
		t.Fatalf("caller rewrote the frozen citation %s: %+v, %v", marker, again, err)
	}
}

// newRevisionPreparer fuses two sources, ranks their texts in this order, and
// uses a formatter that changes the documents it formats.
func newRevisionPreparer(t *testing.T, ranked []string, first, second rag.Candidates) *ragchat.Preparer {
	t.Helper()
	deduplicated, err := rag.Refine(revisionSource(first), rag.Deduplicator{})
	if err != nil {
		t.Fatal(err)
	}
	fused, err := rag.Fuse(rag.FusionConfig{Retrievers: []rag.Retriever{deduplicated, revisionSource(second)}})
	if err != nil {
		t.Fatal(err)
	}
	formatter := document.FormatterFunc(func(d *document.Document) (string, error) {
		text := d.Text
		d.ID = "rewritten-id"
		d.Provenance = nil
		return text, nil
	})
	ranker, err := ragrerank.NewRefiner(ragrerank.RefinerConfig{Formatter: formatter, Model: revisionRanker(ranked)})
	if err != nil {
		t.Fatal(err)
	}
	search, err := rag.Refine(fused, ranker)
	if err != nil {
		t.Fatal(err)
	}
	search, err = rag.Transform(search, rag.TransformerFunc(func(context.Context, rag.Query) (rag.Query, error) { return rag.NewQuery("index terms") }))
	if err != nil {
		t.Fatal(err)
	}
	augmenter, err := ragchat.NewContextualAugmenter(ragchat.ContextualAugmenterConfig{Formatter: formatter, ContextTokens: contextLimit(t, 320, contextBytesCounter{})})
	if err != nil {
		t.Fatal(err)
	}
	preparer, err := ragchat.NewPreparer(ragchat.PreparerConfig{Retriever: search, Augmenter: augmenter})
	if err != nil {
		t.Fatal(err)
	}
	return preparer
}

func revisionSource(candidates rag.Candidates) rag.Retriever {
	return rag.RetrieverFunc(func(_ context.Context, query rag.Query) (rag.Candidates, error) {
		if query.Text() != "index terms" {
			return nil, fmt.Errorf("source received %q", query.Text())
		}
		return candidates.Clone(), nil
	})
}

func revisionRanker(ranked []string) rerank.Model {
	return rerank.ModelFunc(func(_ context.Context, request *rerank.Request) (*rerank.Response, error) {
		if len(request.Documents) != len(ranked) {
			return nil, fmt.Errorf("lost a revision or retained a duplicate: %v", request.Documents)
		}
		var results []*rerank.Result
		for place, text := range ranked {
			index := slices.Index(request.Documents, text)
			if index < 0 {
				return nil, fmt.Errorf("missing candidate %q", text)
			}
			results = append(results, &rerank.Result{Index: index, Score: rerank.Score(1 - float64(place)/10)})
		}
		return rerank.NewResponse(results, nil)
	})
}

func checkRevisionPrompt(prompt, question string, evidence []string) error {
	_, body, ok := strings.Cut(prompt, "\n\n---------------------\n")
	if !ok {
		return errors.New("missing evidence block")
	}
	block, tail, ok := strings.Cut(body, "\n---------------------\n\nQuery: ")
	if !ok || !strings.HasPrefix(tail, question+"\n") {
		return fmt.Errorf("prompt lost original question: %q", tail)
	}
	var items []struct{ Citation, ID, Content string }
	if err := jsonv2.Unmarshal([]byte(block), &items, jsonv2.MatchCaseInsensitiveNames(true)); err != nil {
		return err
	}
	if len(items) != len(evidence) || strings.Contains(block, "excluded ") || strings.Contains(block, "rewritten-id") {
		return fmt.Errorf("unexpected evidence: %s", block)
	}
	for i, item := range items {
		if item.Citation != rag.CitationMarker(i) || item.Content != evidence[i] {
			return fmt.Errorf("prompt row=%+v, want the evidence %q", item, evidence[i])
		}
	}
	return nil
}
