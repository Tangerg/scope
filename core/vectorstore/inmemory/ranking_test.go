package inmemory_test

import (
	"fmt"
	"math"
	"testing"

	"github.com/Tangerg/scope/core/document"
	"github.com/Tangerg/scope/core/vectorstore"
	"github.com/Tangerg/scope/core/vectorstore/inmemory"
)

// The first coordinate encodes an exact score. Every score has multiple IDs,
// so any cutoff must preserve the secondary order as well.
func TestQuerySelectsExactRanksAcrossScoreTies(t *testing.T) {
	store, err := inmemory.NewStore(t.Context(), inmemory.StoreConfig{
		Space: testSpace, Dimensions: 1,
		Similarity: func(pair inmemory.Pair) vectorstore.Score {
			left, right := pair.At(0)
			return vectorstore.Score(left * right)
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	const (
		maxLevel = 16
		minLevel = 4
		ties     = 11
		eligible = (maxLevel - minLevel + 1) * ties
	)
	var records []vectorstore.Record
	for level := 0; level <= maxLevel; level++ {
		for letter := 'a'; letter < 'a'+ties; letter++ {
			id := fmt.Sprintf("%02d-%c", level, letter)
			records = append(records, vectorstore.Record{
				Document: &document.Document{ID: id, Text: id},
				Values:   []float64{float64(level) / maxLevel},
			})
		}
	}
	if err := store.Upsert(t.Context(), &vectorstore.Batch{Space: testSpace, Records: records}); err != nil {
		t.Fatal(err)
	}
	for _, k := range []int{0, 1, ties, ties + 1, len(records) / 2, len(records)/2 + 1, eligible, math.MaxInt} {
		q := &vectorstore.Query{Space: testSpace, Values: []float64{1}, Options: vectorstore.SearchOptions{TopK: k, MinScore: vectorstore.Score(minLevel) / maxLevel}}
		got, err := search(store, t.Context(), q)
		if err != nil {
			t.Fatal(err)
		}
		if want := min(q.Options.ResultLimit(), eligible); len(got) != want {
			t.Fatalf("TopK=%d: got %d results, want %d", k, len(got), want)
		}
		for i, hit := range got {
			level := maxLevel - i/ties
			id := fmt.Sprintf("%02d-%c", level, 'a'+i%ties)
			if hit.Document.ID != id || hit.Score != vectorstore.Score(level)/maxLevel {
				t.Fatalf("TopK=%d: rank %d got %q (%v), want %q (%d/%d)", k, i, hit.Document.ID, hit.Score, id, level, maxLevel)
			}
		}
	}
}
