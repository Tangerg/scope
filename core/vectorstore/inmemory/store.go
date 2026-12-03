package inmemory

import (
	"cmp"
	"context"
	"fmt"
	"slices"
	"sync"

	"github.com/samber/lo"

	"github.com/Tangerg/scope/core/document"
	"github.com/Tangerg/scope/core/vectorstore"
	"github.com/Tangerg/scope/core/vectorstore/filter"
)

// StoreConfig binds one immutable coordinate space and dimension. A nil Similarity selects CosineSimilarity.
type StoreConfig struct {
	Space      vectorstore.SpaceID
	Dimensions int

	Similarity Similarity
}

func (s *StoreConfig) applyDefaults() {
	if s.Similarity == nil {
		s.Similarity = CosineSimilarity
	}
}

func (s StoreConfig) Validate() error {
	if err := s.Space.Validate(); err != nil {
		return err
	}
	if s.Dimensions < 1 {
		return fmt.Errorf("%w: dimension must be positive", vectorstore.ErrInvalidRequest)
	}
	return nil
}

type record struct {
	doc       *document.Document
	embedding []float64
}

var (
	_ vectorstore.Upserter      = (*Store)(nil)
	_ vectorstore.Querier       = (*Store)(nil)
	_ vectorstore.FilterDeleter = (*Store)(nil)
	_ vectorstore.IDDeleter     = (*Store)(nil)
)

// Store is a concurrency-safe, in-process vector store. Upsert snapshots documents and coordinates
// and Query scores one snapshot and returns detached results in deterministic
// score order. Concurrent updates can proceed during scoring. Query scans
// the full index; all records are lost when the process exits.
type Store struct {
	space      vectorstore.SpaceID
	similarity Similarity
	dimensions int

	mu      sync.RWMutex
	records map[string]record
}

func NewStore(_ context.Context, config StoreConfig) (*Store, error) {
	config.applyDefaults()
	if err := config.Validate(); err != nil {
		return nil, err
	}
	return &Store{space: config.Space, dimensions: config.Dimensions,
		similarity: config.Similarity,
		records:    map[string]record{},
	}, nil
}

func (s *Store) Len() int {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return len(s.records)
}

// CheckDocuments rejects an invalid space or document set before an index
// writer spends an embedding call. The memory store supports complete media.
func (s *Store) CheckDocuments(ctx context.Context, space vectorstore.SpaceID, docs []*document.Document) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if err := space.Require(s.space); err != nil {
		return err
	}
	return vectorstore.ValidateDocuments(docs)
}

func (s *Store) Upsert(ctx context.Context, batch *vectorstore.Batch) error {
	if err := batch.ValidateFor(s.space); err != nil {
		return err
	}
	if err := vectorstore.RequireWidth(batch.Records[0].Values, s.dimensions); err != nil {
		return err
	}
	owned := make([]record, len(batch.Records))
	for i, r := range batch.Records {
		if err := ctx.Err(); err != nil {
			return err
		}
		owned[i] = record{doc: r.Document.Clone(), embedding: slices.Clone(r.Values)}
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := ctx.Err(); err != nil {
		return fmt.Errorf("inmemory: index documents: %w", err)
	}
	for _, r := range owned {
		s.records[r.doc.ID] = r
	}
	return nil
}

const searchMode = vectorstore.SearchModeSemantic

func (s *Store) CheckQuery(ctx context.Context, space vectorstore.SpaceID, opts vectorstore.SearchOptions) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if err := space.Require(s.space); err != nil {
		return err
	}
	if err := opts.Validate(); err != nil {
		return err
	}
	return opts.RequireMode(searchMode)
}

func (s *Store) Query(ctx context.Context, req *vectorstore.Query) (*vectorstore.SearchResponse, error) {
	if err := req.ValidateFor(s.space); err != nil {
		return nil, fmt.Errorf("inmemory: search: %w", err)
	}
	if err := ctx.Err(); err != nil {
		return nil, fmt.Errorf("inmemory: search: %w", err)
	}
	if err := req.Options.RequireMode(searchMode); err != nil {
		return nil, fmt.Errorf("inmemory: search: %w", err)
	}

	candidates, err := s.searchCandidates(ctx, req.Values, req.Options)
	if err != nil {
		return nil, err
	}
	slices.SortStableFunc(candidates, func(a, b scoredDocument) int {
		return cmp.Or(cmp.Compare(b.score, a.score), cmp.Compare(a.doc.ID, b.doc.ID))
	})

	limit := min(req.Options.ResultLimit(), len(candidates))
	out := make([]*vectorstore.SearchResult, 0, limit)
	for i := range limit {
		out = append(out, &vectorstore.SearchResult{Document: candidates[i].doc.Clone(), Score: candidates[i].score})
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	response := &vectorstore.SearchResponse{Results: out}
	if err := req.ValidateResponse(response); err != nil {
		return nil, err
	}
	return response, nil
}

type scoredDocument struct {
	doc   *document.Document
	score vectorstore.Score
}

// Upsert replaces entire records. Borrowing their immutable contents fixes
// query membership and values while leaving the index unlocked during scoring.
func (s *Store) snapshot() []record {
	s.mu.RLock()
	defer s.mu.RUnlock()
	records := make([]record, 0, len(s.records))
	for _, rec := range s.records {
		records = append(records, rec)
	}
	return records
}

func (s *Store) searchCandidates(ctx context.Context, query []float64, options vectorstore.SearchOptions) ([]scoredDocument, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if err := vectorstore.RequireWidth(query, s.dimensions); err != nil {
		return nil, err
	}
	records := s.snapshot()
	candidates := make([]scoredDocument, 0, len(records))
	for _, rec := range records {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		matched, err := filter.Match(options.Filter, rec.doc.Metadata)
		if err != nil {
			return nil, fmt.Errorf("inmemory: search: %w", err)
		}
		if !matched {
			continue
		}
		score := s.similarity(query, rec.embedding)
		if err := score.Validate(); err != nil {
			return nil, fmt.Errorf("inmemory: search: similarity score: %w", err)
		}
		if score < options.MinScore {
			continue
		}
		candidates = append(candidates, scoredDocument{doc: rec.doc, score: score})
	}
	return candidates, ctx.Err()
}

func (s *Store) DeleteWhere(ctx context.Context, expr filter.Predicate) error {
	if lo.IsNil(expr) {
		return vectorstore.ErrMissingFilter
	}
	if err := expr.Validate(); err != nil {
		return fmt.Errorf("inmemory: delete by filter: %w", err)
	}

	s.mu.Lock()
	defer s.mu.Unlock()
	if err := ctx.Err(); err != nil {
		return err
	}
	// Every record is evaluated before any is removed, so an evaluation error
	// or cancellation leaves the store exactly as it was.
	var matched []string
	for id, rec := range s.records {
		if err := ctx.Err(); err != nil {
			return fmt.Errorf("inmemory: delete by filter: %w", err)
		}
		match, err := filter.Match(expr, rec.doc.Metadata)
		if err != nil {
			return fmt.Errorf("inmemory: delete by filter: %w", err)
		}
		if match {
			matched = append(matched, id)
		}
	}
	for _, id := range matched {
		delete(s.records, id)
	}
	return nil
}

func (s *Store) DeleteIDs(ctx context.Context, ids []string) error {
	if err := ctx.Err(); err != nil {
		return fmt.Errorf("inmemory: delete by ID: %w", err)
	}
	ids, err := vectorstore.DistinctIDs(ids)
	if err != nil {
		return fmt.Errorf("inmemory: delete by ID: %w", err)
	}
	if len(ids) == 0 {
		return nil
	}

	s.mu.Lock()
	defer s.mu.Unlock()
	if err := ctx.Err(); err != nil {
		return fmt.Errorf("inmemory: delete by ID: %w", err)
	}
	for _, id := range ids {
		delete(s.records, id)
	}
	return nil
}

// Clear removes all records while retaining the bound coordinate space.
func (s *Store) Clear() {
	s.mu.Lock()
	defer s.mu.Unlock()
	clear(s.records)
}
