package inmemory

import (
	"cmp"
	"slices"

	"github.com/Tangerg/scope/core/vectorstore"
)

// Keep one window of winners and at most one window of challengers. The
// previous Kth result is a safe cutoff until the next reduction can improve it.
type ranking struct {
	limit  int
	hits   []vectorstore.SearchResult
	cutoff *vectorstore.SearchResult
}

func newRanking(limit, size int) ranking {
	limit = min(limit, size)
	return ranking{limit: limit, hits: make([]vectorstore.SearchResult, 0, min(2*limit, size))}
}

func (r *ranking) add(hit vectorstore.SearchResult) {
	if r.cutoff != nil && compareResults(hit, *r.cutoff) >= 0 {
		return
	}
	if len(r.hits) == cap(r.hits) {
		r.top()
		r.cutoff = &r.hits[r.limit-1]
	}
	r.hits = append(r.hits, hit)
}

func (r *ranking) top() []vectorstore.SearchResult {
	slices.SortFunc(r.hits, compareResults)
	r.hits = r.hits[:min(r.limit, len(r.hits))]
	return r.hits
}

func compareResults(a, b vectorstore.SearchResult) int {
	if a.Score != b.Score {
		return cmp.Compare(b.Score, a.Score)
	}
	return cmp.Compare(a.Document.ID, b.Document.ID)
}
