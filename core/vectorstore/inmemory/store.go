package inmemory

import (
	"context"
	"fmt"

	"slices"
	"sync"

	"github.com/Tangerg/scope/core/document"
	"github.com/Tangerg/scope/core/vectorstore"
	"github.com/Tangerg/scope/core/vectorstore/filter"
)

// StoreConfig binds one immutable coordinate space and dimension. A nil Similarity selects [Pair.Cosine].
type StoreConfig struct {
	Space      vectorstore.SpaceID
	Dimensions int

	Similarity Similarity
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
	embedding embedding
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

	mu            sync.Mutex
	records       map[string]*record
	snapshotCache []*record
}

func NewStore(_ context.Context, config StoreConfig) (*Store, error) {
	if err := config.Validate(); err != nil {
		return nil, err
	}
	return &Store{
		space:      config.Space,
		dimensions: config.Dimensions,
		similarity: config.Similarity,
		records:    make(map[string]*record),
	}, nil
}

func (s *Store) Len() int {
	s.mu.Lock()
	defer s.mu.Unlock()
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
	owned := make([]*record, len(batch.Records))
	for i, r := range batch.Records {
		if err := ctx.Err(); err != nil {
			return err
		}
		owned[i] = &record{doc: r.Document.Clone(), embedding: measure(slices.Clone(r.Values))}
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := ctx.Err(); err != nil {
		return fmt.Errorf("inmemory: index documents: %w", err)
	}
	records := s.writableLocked()
	for _, r := range owned {
		records[r.doc.ID] = r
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
	options := req.Options
	if err := options.RequireMode(searchMode); err != nil {
		return nil, fmt.Errorf("inmemory: search: %w", err)
	}
	if err := vectorstore.RequireWidth(req.Values, s.dimensions); err != nil {
		return nil, fmt.Errorf("inmemory: search: %w", err)
	}
	hits, err := s.search(ctx, req.Values, options)
	if err != nil {
		return nil, fmt.Errorf("inmemory: search: %w", err)
	}
	out := make([]*vectorstore.SearchResult, len(hits))
	for i, hit := range hits {
		out[i] = &vectorstore.SearchResult{Document: hit.Document.Clone(), Score: hit.Score}
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	return &vectorstore.SearchResponse{Results: out}, nil
}

// Upsert replaces whole records. Readers share one immutable slice until
// the next write, and unfinished searches can keep using the previous slice.
func (s *Store) snapshot() []*record {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.snapshotCache == nil {
		s.snapshotCache = make([]*record, 0, len(s.records))
		for _, rec := range s.records {
			s.snapshotCache = append(s.snapshotCache, rec)
		}
	}
	return s.snapshotCache
}

func (s *Store) writableLocked() map[string]*record {
	s.snapshotCache = nil
	return s.records
}

func (s *Store) search(ctx context.Context, query []float64, options vectorstore.SearchOptions) ([]vectorstore.SearchResult, error) {
	similarity := s.similarity
	if similarity == nil {
		similarity = Pair.Cosine
	} else {
		// Only a caller-provided metric can keep a pair after Query returns.
		query = slices.Clone(query)
	}
	input := measure(query)
	view := s.snapshot()
	best := newRanking(options.ResultLimit(), len(view))
	for _, rec := range view {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		matched, err := filter.Match(options.Filter, rec.doc.Metadata)
		if err != nil {
			return nil, err
		}
		if !matched {
			continue
		}
		score := similarity(Pair{left: input, right: rec.embedding})
		if err := score.Validate(); err != nil {
			return nil, fmt.Errorf("similarity score: %w", err)
		}
		if score >= options.MinScore {
			best.add(vectorstore.SearchResult{Document: rec.doc, Score: score})
		}
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	return best.top(), nil
}

func (s *Store) DeleteWhere(ctx context.Context, expr filter.Predicate) error {
	if err := expr.Validate(); err != nil {
		return fmt.Errorf("inmemory: delete by filter: %w", err)
	}

	s.mu.Lock()
	defer s.mu.Unlock()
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
	return s.deleteLocked(ctx, matched)
}

func (s *Store) DeleteIDs(ctx context.Context, ids []string) error {
	if err := ctx.Err(); err != nil {
		return fmt.Errorf("inmemory: delete by ID: %w", err)
	}
	ids, err := vectorstore.DistinctIDs(ids)
	if err != nil {
		return fmt.Errorf("inmemory: delete by ID: %w", err)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.deleteLocked(ctx, ids)
}

func (s *Store) deleteLocked(ctx context.Context, ids []string) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if len(ids) == 0 || len(s.records) == 0 {
		return nil
	}
	records := s.writableLocked()
	for _, id := range ids {
		delete(records, id)
	}
	return nil
}

// Clear removes all records while retaining the bound coordinate space.
func (s *Store) Clear() {
	s.mu.Lock()
	defer s.mu.Unlock()
	clear(s.writableLocked())
}
