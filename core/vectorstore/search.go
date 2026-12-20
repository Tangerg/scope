package vectorstore

import (
	"cmp"
	"encoding/json/jsontext"
	"errors"
	"fmt"
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/Tangerg/scope/core/document"
	"github.com/Tangerg/scope/core/vectorstore/filter"
	"github.com/Tangerg/scope/jsonschema/jsoncodec"
)

const DefaultTopK = 5

// SearchMode selects how a store ranks a query. Semantic is the zero value,
// so it has exactly one spelling. Stores must reject an unsupported mode
// rather than silently substitute another.
type SearchMode string

const (
	SearchModeSemantic SearchMode = ""
	SearchModeHybrid   SearchMode = "hybrid"
)

const searchModeSemanticName = "semantic"

func (s SearchMode) Valid() bool {
	return s == SearchModeSemantic || s == SearchModeHybrid
}

func (s SearchMode) String() string {
	if s == SearchModeSemantic {
		return searchModeSemanticName
	}
	return string(s)
}

// SearchOptions owns the policies applied to a relevance search. Semantic is
// the zero-value mode; hybrid combines semantic and lexical evidence.
type SearchOptions struct {
	// TopK limits the result count. Zero uses DefaultTopK.
	TopK     int   `json:"top_k,omitzero"`
	MinScore Score `json:"min_score,omitzero"`
	// Filter is encoded as its canonical filter DSL string. An omitted or null
	// JSON filter means no predicate; a present string must parse successfully.
	Filter filter.Predicate `json:"filter,omitzero"`
	Mode   SearchMode       `json:"mode,omitempty"`
}

type wireSearchOptions SearchOptions

func (s SearchOptions) Validate() error {
	if s.TopK < 0 {
		return fmt.Errorf("%w: top K must not be negative, got %d", ErrInvalidOptions, s.TopK)
	}
	if err := s.MinScore.Validate(); err != nil {
		return fmt.Errorf("%w: minimum score: %w", ErrInvalidOptions, err)
	}
	if !s.Mode.Valid() {
		return fmt.Errorf("%w: unknown search mode %q", ErrInvalidOptions, s.Mode)
	}
	if s.Mode == SearchModeHybrid && s.MinScore != MinRelevanceScore {
		return fmt.Errorf("%w: minimum score is not portable across hybrid fusion algorithms", ErrInvalidOptions)
	}
	if !s.Filter.IsZero() {
		if err := s.Filter.Validate(); err != nil {
			return fmt.Errorf("%w: filter: %w", ErrInvalidOptions, err)
		}
	}
	return nil
}

// ValidateQuery checks the search policy and its lexical input before
// spending an embedding call or sending coordinates to a store.
func (s SearchOptions) ValidateQuery(lexicalText string) error {
	if err := s.Validate(); err != nil {
		return err
	}
	return s.validateLexicalText(lexicalText)
}

func (s SearchOptions) validateLexicalText(lexicalText string) error {
	if s.Mode == SearchModeHybrid {
		if !utf8.ValidString(lexicalText) || strings.TrimSpace(lexicalText) == "" {
			return fmt.Errorf("%w: hybrid search requires non-blank UTF-8 lexical text", ErrInvalidRequest)
		}
	} else if lexicalText != "" {
		return fmt.Errorf("%w: semantic search takes no lexical text", ErrInvalidRequest)
	}
	return nil
}

// RequireMode rejects the mode of already validated options before provider
// I/O when the store cannot implement it without changing its semantics.
func (s SearchOptions) RequireMode(supported ...SearchMode) error {
	if slices.Contains(supported, s.Mode) {
		return nil
	}
	return fmt.Errorf("%w: %s", ErrUnsupportedSearchMode, s.Mode)
}

func (s SearchOptions) ResultLimit() int {
	if s.TopK == 0 {
		return DefaultTopK
	}
	return s.TopK
}

// RequireResultLimit rejects an effective result limit above what the store
// can return from one native search; truncating it would change the results.
func (s SearchOptions) RequireResultLimit(maximum int) error {
	if limit := s.ResultLimit(); limit > maximum {
		return fmt.Errorf("%w: top K %d exceeds the native maximum %d", ErrInvalidOptions, limit, maximum)
	}
	return nil
}

func (s *SearchOptions) MarshalJSONTo(encoder *jsontext.Encoder) error {
	if err := s.Validate(); err != nil {
		return err
	}
	return jsoncodec.Encode(encoder, (*wireSearchOptions)(s))
}

func (s *SearchOptions) UnmarshalJSONFrom(decoder *jsontext.Decoder) error {
	return jsoncodec.Admit(decoder, (*wireSearchOptions)(s), ErrInvalidOptions, "search options", func(value *wireSearchOptions) error {
		return SearchOptions(*value).Validate()
	})
}

type SearchResult struct {
	Document *document.Document `json:"document"`
	Score    Score              `json:"score"`
}

func NewSearchResult(matched *document.Document, score Score) (SearchResult, error) {
	result := SearchResult{Document: matched, Score: score}
	if err := result.Validate(); err != nil {
		return SearchResult{}, fmt.Errorf("vectorstore: create search result: %w", err)
	}
	return result, nil
}

// Compare orders valid results by decreasing score and then by document ID.
// Native rankings with their own tie order retain that order instead.
func (s SearchResult) Compare(other SearchResult) int {
	if order := cmp.Compare(other.Score, s.Score); order != 0 {
		return order
	}
	return strings.Compare(s.Document.ID, other.Document.ID)
}

func (s SearchResult) Validate() error {
	if err := ValidateDocument(s.Document); err != nil {
		return fmt.Errorf("%w: result: %w", ErrInvalidResponse, err)
	}
	if err := s.Score.Validate(); err != nil {
		return fmt.Errorf("%w: result score: %w", ErrInvalidResponse, err)
	}
	return nil
}

func (s SearchResult) validateFilter(predicate filter.Predicate) error {
	matches, err := filter.Match(predicate, s.Document.Metadata)
	if err != nil {
		return fmt.Errorf("evaluate metadata filter: %w", err)
	}
	if !matches {
		return errors.New("document does not match the requested metadata filter")
	}
	return nil
}

func (s *SearchResult) MarshalJSONTo(encoder *jsontext.Encoder) error {
	err := validateStorage(s.Document)
	if err == nil {
		err = jsoncodec.Encode(encoder, (*wireSearchResult)(s))
	}
	if err != nil {
		return fmt.Errorf("%w: result: %w", ErrInvalidResponse, storedError(err))
	}
	return nil
}

func (s *SearchResult) UnmarshalJSONFrom(decoder *jsontext.Decoder) error {
	type wire struct {
		Document *document.Document `json:"document"`
		Score    *Score             `json:"score"`
	}
	decoded, err := jsoncodec.Decode[wire](decoder)
	if err != nil {
		return fmt.Errorf("%w: decode search result: %w", ErrInvalidResponse, storedError(err))
	}
	if decoded.Score == nil {
		return fmt.Errorf("%w: search result requires score", ErrInvalidResponse)
	}
	if err := validateStorage(decoded.Document); err != nil {
		return fmt.Errorf("%w: result: %w", ErrInvalidResponse, storedError(err))
	}
	*s = SearchResult{Document: decoded.Document, Score: *decoded.Score}
	return nil
}

// SearchResponse reports each document identity at most once, in descending
// score order. JSON requires a results array; an empty array reports no matches.
type SearchResponse struct {
	Results []SearchResult `json:"results"`
}

func (s *SearchResponse) Validate() error {
	if s == nil {
		return fmt.Errorf("%w: response is nil", ErrInvalidResponse)
	}
	for index, result := range s.Results {
		if err := result.Validate(); err != nil {
			return fmt.Errorf("%w: results[%d]: %w", ErrInvalidResponse, index, err)
		}
	}
	return s.validateRanking()
}

func (s *SearchResponse) validateRanking() error {
	if len(s.Results) < 2 {
		return nil
	}
	identities := make(documentIDs, len(s.Results))
	for index, result := range s.Results {
		if err := identities.add(result.Document, index); err != nil {
			return fmt.Errorf("%w: %w", ErrInvalidResponse, err)
		}
		if index > 0 && s.Results[index-1].Score < result.Score {
			return fmt.Errorf("%w: results are not sorted by descending score at index %d", ErrInvalidResponse, index)
		}
	}
	return nil
}

func (s *SearchResponse) MarshalJSONTo(encoder *jsontext.Encoder) error {
	if err := s.validateRanking(); err != nil {
		return err
	}
	return jsoncodec.Encode(encoder, (*wireSearchResponse)(s))
}

func (s *SearchResponse) UnmarshalJSONFrom(decoder *jsontext.Decoder) error {
	return jsoncodec.Admit(decoder, (*wireSearchResponse)(s), ErrInvalidResponse, "search response", func(value *wireSearchResponse) error {
		if value.Results == nil {
			return fmt.Errorf("%w: search response requires results", ErrInvalidResponse)
		}
		return (*SearchResponse)(value).validateRanking()
	})
}

// ValidateFor checks a reply against the search options admitted before
// execution. It never filters a truncated top-K result to mask a violation.
func (s *SearchResponse) ValidateFor(options SearchOptions) error {
	if err := s.Validate(); err != nil {
		return err
	}
	limit := options.ResultLimit()
	if len(s.Results) > limit {
		return fmt.Errorf("%w: got %d results, top K is %d", ErrInvalidResponse, len(s.Results), limit)
	}
	for index, result := range s.Results {
		if result.Score < options.MinScore {
			return fmt.Errorf("%w: results[%d] score %v is below minimum score %v",
				ErrInvalidResponse, index, result.Score, options.MinScore)
		}
		if err := result.validateFilter(options.Filter); err != nil {
			return fmt.Errorf("%w: results[%d]: %w", ErrInvalidResponse, index, err)
		}
	}
	return nil
}

func (s *SearchResponse) First() (SearchResult, bool) {
	if s == nil || len(s.Results) == 0 {
		return SearchResult{}, false
	}
	return s.Results[0], true
}

func (s *SearchResponse) Documents() []*document.Document {
	if s == nil {
		return nil
	}
	documents := make([]*document.Document, len(s.Results))
	for i, result := range s.Results {
		documents[i] = result.Document
	}
	return documents
}

func (SearchOptions) JSONSchemaModel() any { return wireSearchOptions{} }

type wireSearchResult SearchResult

func (SearchResult) JSONSchemaModel() any { return wireSearchResult{} }

type wireSearchResponse SearchResponse

func (SearchResponse) JSONSchemaModel() any { return wireSearchResponse{} }
