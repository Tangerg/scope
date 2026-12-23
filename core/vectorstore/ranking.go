package vectorstore

import (
	"fmt"
	"slices"

	"github.com/Tangerg/scope/core/document"
)

// Ranking selects and orders the answer to a query from the hits a store reads,
// in any order and across any number of native searches. It retains at most
// twice the result limit.
type Ranking struct {
	options   SearchOptions
	hits      []SearchResult
	hasCutoff bool
}

func NewRanking(options SearchOptions) *Ranking { return &Ranking{options: options} }

// Add considers one hit. An invalid score is an error even for a hit that would
// be dropped, because the same metric ranked all the others.
func (r *Ranking) Add(doc *document.Document, score Score) error {
	if err := score.Validate(); err != nil {
		return fmt.Errorf("%w: document %q: %w", ErrInvalidResponse, doc.ID, err)
	}
	hit := SearchResult{Document: doc, Score: score}
	limit := r.options.ResultLimit()
	if score < r.options.MinScore || r.hasCutoff && hit.compare(r.hits[limit-1]) >= 0 {
		return nil
	}
	if len(r.hits)/2 >= limit {
		r.reduce(limit)
		r.hasCutoff = true
	}
	r.hits = append(r.hits, hit)
	return nil
}

// Response returns the best hits at or above the minimum score, ordered by
// score and then by document ID.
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
