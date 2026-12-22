package vectorstore_test

import (
	"errors"
	"fmt"
	"math"
	"math/rand/v2"
	"slices"
	"testing"

	"github.com/Tangerg/scope/core/document"
	"github.com/Tangerg/scope/core/vectorstore"
	"github.com/Tangerg/scope/core/vectorstore/filter"
)

func rankedIDs(t *testing.T, options vectorstore.SearchOptions, hits []vectorstore.SearchResult) []string {
	t.Helper()
	ranking := vectorstore.NewRanking(options)
	for _, hit := range hits {
		if err := ranking.Add(hit.Document, hit.Score); err != nil {
			t.Fatal(err)
		}
	}
	response, err := ranking.Response()
	if err != nil {
		t.Fatal(err)
	}
	var ids []string
	for _, result := range response.Results {
		ids = append(ids, result.Document.ID)
	}
	return ids
}

// Every score is shared by several documents, so any cutoff has to break the
// tie by identity whatever order the hits arrive in.
func TestRankingKeepsTheNearestHitsInAnyArrivalOrder(t *testing.T) {
	const levels, ties = 8, 5
	var hits []vectorstore.SearchResult
	var want []string
	for level := levels; level >= 0; level-- {
		for tie := range ties {
			id := fmt.Sprintf("%d-%d", levels-level, tie)
			hits = append(hits, vectorstore.SearchResult{Document: &document.Document{ID: id, Text: id}, Score: vectorstore.Score(level) / levels})
			if level >= levels/2 {
				want = append(want, id)
			}
		}
	}
	random := rand.New(rand.NewPCG(7, 11))
	for _, topK := range []int{1, ties, ties + 1, len(want) - 1, len(want), len(hits), math.MaxInt} {
		for range 20 {
			random.Shuffle(len(hits), func(i, j int) { hits[i], hits[j] = hits[j], hits[i] })
			got := rankedIDs(t, vectorstore.SearchOptions{TopK: topK, MinScore: 0.5}, hits)
			if !slices.Equal(got, want[:min(topK, len(want))]) {
				t.Fatalf("top %d = %v, want %v", topK, got, want[:min(topK, len(want))])
			}
		}
	}
	if got := rankedIDs(t, vectorstore.SearchOptions{MinScore: 1}, nil); got != nil {
		t.Fatalf("no hits ranked %v", got)
	}
}

func TestRankingRejectsAnInvalidScoreItWouldDrop(t *testing.T) {
	ranking := vectorstore.NewRanking(vectorstore.SearchOptions{TopK: 1, MinScore: 1})
	if err := ranking.Add(&document.Document{ID: "best", Text: "text"}, 1); err != nil {
		t.Fatal(err)
	}
	for _, score := range []vectorstore.Score{vectorstore.Score(math.NaN()), -0.1, 1.1} {
		err := ranking.Add(&document.Document{ID: "broken", Text: "text"}, score)
		if !errors.Is(err, vectorstore.ErrInvalidResponse) || !errors.Is(err, vectorstore.ErrInvalidScore) {
			t.Fatalf("score %v: %v", score, err)
		}
	}
}

func TestRankingAdmitsItsAnswer(t *testing.T) {
	stored := &document.Document{ID: "one", Text: "text"}
	for name, test := range map[string]struct {
		options vectorstore.SearchOptions
		hits    []*document.Document
		want    error
	}{
		"repeated identity":        {hits: []*document.Document{stored, stored}, want: vectorstore.ErrDuplicateDocumentID},
		"document without content": {hits: []*document.Document{{ID: "empty"}}, want: vectorstore.ErrInvalidDocument},
		"filtered out":             {options: vectorstore.SearchOptions{Filter: filter.EQ("kind", "other")}, hits: []*document.Document{stored}, want: vectorstore.ErrInvalidResponse},
	} {
		t.Run(name, func(t *testing.T) {
			ranking := vectorstore.NewRanking(test.options)
			for _, doc := range test.hits {
				if err := ranking.Add(doc, 0.5); err != nil {
					t.Fatal(err)
				}
			}
			if response, err := ranking.Response(); response != nil || !errors.Is(err, test.want) {
				t.Fatalf("response = %v, %v, want %v", response, err, test.want)
			}
		})
	}
}
