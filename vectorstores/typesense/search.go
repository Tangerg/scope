package typesense

import (
	"encoding/json"
	jsonv2 "encoding/json/v2"
	"errors"
	"fmt"
	"net/http"

	"github.com/samber/lo"

	"github.com/Tangerg/scope/core/vectorstore"
)

// Native rank counts every admitted hit, including hits below MinScore. Using
// the ranked result count as a cursor would change both pagination and fusion
// scores. The seen identities are the single source of the consumed rank.
type searchSession struct {
	schema  collectionSchema
	options vectorstore.SearchOptions
	query   searchQuery
	seen    map[string]struct{}
	page    int
	total   *int
	ranking *vectorstore.Ranking
}

func newSearchSession(schema collectionSchema, options vectorstore.SearchOptions, query searchQuery, keys []string) *searchSession {
	session := &searchSession{
		schema: schema, options: options, query: query, page: 1,
		seen: make(map[string]struct{}), ranking: vectorstore.NewRanking(options),
	}
	if !options.Filter.IsZero() {
		session.query.FilterBy = new(keyFilter(keys))
	}
	return session
}

func (s *searchSession) requestBody() ([]byte, error) {
	query := s.query
	query.Page = new(s.page)
	return jsonv2.Marshal(struct {
		Searches []searchQuery `json:"searches"`
	}{Searches: []searchQuery{query}})
}

func (s *searchSession) admitPage(raw []byte) (bool, error) {
	var wire struct {
		Results []searchPage `json:"results"`
	}
	if err := jsonv2.Unmarshal(raw, &wire); err != nil {
		return false, err
	}
	if len(wire.Results) != 1 {
		return false, errors.New("typesense: multi-search must return exactly one result")
	}
	page := wire.Results[0]
	if err := page.validate(); err != nil {
		return false, err
	}
	if s.total == nil {
		s.total = new(*page.Found)
	} else if *s.total != *page.Found {
		return false, errors.New("typesense: native result count changed during pagination")
	}
	for _, hit := range *page.Hits {
		if err := s.admitHit(hit); err != nil {
			return false, err
		}
	}
	if len(s.seen) > *s.total {
		return false, errors.New("typesense: native search returned more hits than its reported result count")
	}
	if len(s.seen) >= min(*s.total, s.options.ResultLimit()) {
		return true, nil
	}
	if len(*page.Hits) < *s.query.PerPage {
		return false, errors.New("typesense: native search ended before its reported result count")
	}
	s.page++
	return false, nil
}

func (s *searchSession) admitHit(hit searchHit) error {
	record, doc, err := s.schema.decodeDocument(hit.Document)
	if err != nil {
		return err
	}
	// Page-numbered pagination over a live collection can repeat a hit.
	if _, duplicate := s.seen[*record.ID]; duplicate {
		return errors.New("typesense: search repeated a native key")
	}
	score, err := hit.score(s.options.Mode, len(s.seen)+1)
	if err != nil {
		return err
	}
	s.seen[*record.ID] = struct{}{}
	return s.ranking.Add(doc, score)
}

type searchPage struct {
	Code   *int         `json:"code"`
	Error  *string      `json:"error"`
	Found  *int         `json:"found"`
	Hits   *[]searchHit `json:"hits"`
	Cutoff *bool        `json:"search_cutoff"`
}

func (s searchPage) validate() error {
	if s.Error != nil || s.Code != nil && *s.Code >= http.StatusBadRequest {
		return fmt.Errorf("typesense: native search failed: code %d: %s", lo.FromPtr(s.Code), lo.FromPtr(s.Error))
	}
	if s.Found == nil || *s.Found < 0 || s.Hits == nil || s.Cutoff == nil || *s.Cutoff {
		return errors.New("typesense: native search omitted a complete result count, hit array or cutoff acknowledgment")
	}
	return nil
}

type searchHit struct {
	Document       json.RawMessage `json:"document"`
	VectorDistance *float64        `json:"vector_distance"`
}

// score uses the native cosine distance for a semantic search and the native
// rank for a hybrid one, whose fused text and vector ranking has no distance.
func (s searchHit) score(mode vectorstore.SearchMode, rank int) (vectorstore.Score, error) {
	if mode != vectorstore.SearchModeSemantic {
		return vectorstore.Score(1 / float64(rank)), nil
	}
	if s.VectorDistance == nil {
		return 0, errors.New("typesense: semantic hit has no vector distance")
	}
	return vectorstore.ScoreFromCosineDistance(*s.VectorDistance), nil
}
