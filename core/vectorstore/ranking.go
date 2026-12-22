package vectorstore

import (
	"fmt"
	"slices"

	"github.com/Tangerg/scope/core/document"
)

// Ranking builds the answer to one query from the hits a store reads, in any
// order and across any number of native searches. It owns which hits are
// returned and in what order; a store owns reading a hit and scoring it.
//
// It retains at most two result limits of hits: the nearest so far, followed
// by the challengers seen since they were last sorted.
type Ranking struct {
	options SearchOptions
	hits    []SearchResult
	// full reports that hits begins with a sorted result limit, whose last
	// hit is the cutoff a challenger must beat.
	full bool
}

func NewRanking(options SearchOptions) *Ranking { return &Ranking{options: options} }

// Add considers one hit. A score outside its range fails even for a hit that
// would be dropped, because the metric that produced it ranked the others too.
func (r *Ranking) Add(doc *document.Document, score Score) error {
	if err := score.Validate(); err != nil {
		return fmt.Errorf("%w: document %q: %w", ErrInvalidResponse, doc.ID, err)
	}
	hit := SearchResult{Document: doc, Score: score}
	limit := r.options.ResultLimit()
	if score < r.options.MinScore || r.full && hit.compare(r.hits[limit-1]) >= 0 {
		return nil
	}
	if len(r.hits)/2 >= limit {
		r.reduce(limit)
		r.full = true
	}
	r.hits = append(r.hits, hit)
	return nil
}

// Response returns the nearest hits at or above the minimum score, best first
// and then by document ID, and admits them as the answer to the query.
func (r *Ranking) Response() (*SearchResponse, error) {
	r.reduce(r.options.ResultLimit())
	response := &SearchResponse{Results: r.hits}
	if err := response.ValidateFor(r.options); err != nil {
		return nil, err
	}
	return response, nil
}

func (r *Ranking) reduce(limit int) {
	slices.SortFunc(r.hits, SearchResult.compare)
	r.hits = slices.Delete(r.hits, min(limit, len(r.hits)), len(r.hits))
}
