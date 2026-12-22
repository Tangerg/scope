package couchbase

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"unicode/utf8"

	"github.com/couchbase/gocb/v2"

	"github.com/Tangerg/scope/core/document"
	"github.com/Tangerg/scope/core/vectorstore"
	"github.com/Tangerg/scope/core/vectorstore/filter"
)

// Provider is the stable backend name for host-side attribution.
const Provider = "couchbase"

const (
	DefaultScopeName = "_default"

	DefaultSimilarity         = SimilarityDotProduct
	maximumCollectionKeyBytes = 246
)

// StoreConfig wires a host-owned SDK cluster and an exclusively managed document
// collection. The host owns connecting and closing the cluster.
type StoreConfig struct {
	Cluster    *gocb.Cluster
	BucketName string
	ScopeName  string
	Space      vectorstore.SpaceID
	Dimensions int
	Similarity Similarity
	// InitializeSchema creates the collection's default primary query index;
	// the bucket, scope and collection must already exist.
	InitializeSchema bool
}

// CollectionName returns the actual collection the host must provision in its
// chosen bucket and scope. Changing coordinate space or width selects another
// physical collection and cannot mix vectors in an existing one.
func (s StoreConfig) CollectionName() string {
	return s.Space.StorageKey() + "_" + strconv.Itoa(s.Dimensions)
}

func (s StoreConfig) Validate() error {
	s.applyDefaults()
	if s.Cluster == nil {
		return errors.New("couchbase: Cluster is required")
	}
	if err := s.Space.Validate(); err != nil {
		return err
	}
	if s.Dimensions <= 0 {
		return errors.New("couchbase: positive Dimensions required")
	}
	if !s.Similarity.Valid() {
		return fmt.Errorf("couchbase: unsupported Similarity %q", s.Similarity)
	}
	for _, field := range []struct{ name, value string }{{"BucketName", s.BucketName}, {"ScopeName", s.ScopeName}, {"CollectionName", s.CollectionName()}} {
		if err := identifier(field.value).validate(field.name); err != nil {
			return err
		}
	}
	return nil
}

func (s *StoreConfig) applyDefaults() {
	s.ScopeName = cmp.Or(s.ScopeName, DefaultScopeName)

	s.Similarity = cmp.Or(s.Similarity, DefaultSimilarity)
}

var (
	_ vectorstore.Upserter  = (*Store)(nil)
	_ vectorstore.IDDeleter = (*Store)(nil)
)

type Store struct {
	scope      *gocb.Scope
	collection *gocb.Collection
	keyspace   string
	space      vectorstore.SpaceID
	vectors    vectorPolicy
}

func NewStore(ctx context.Context, config StoreConfig) (*Store, error) {
	config.applyDefaults()
	if err := config.Validate(); err != nil {
		return nil, err
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	scope := config.Cluster.Bucket(config.BucketName).Scope(config.ScopeName)
	store := &Store{
		scope: scope, collection: scope.Collection(config.CollectionName()),
		keyspace: fmt.Sprintf("`%s`.`%s`.`%s`", config.BucketName, config.ScopeName, config.CollectionName()),
		space:    config.Space, vectors: vectorPolicy{dimensions: config.Dimensions, similarity: config.Similarity},
	}
	if config.InitializeSchema {
		if err := store.collection.QueryIndexes().CreatePrimaryIndex(&gocb.CreatePrimaryQueryIndexOptions{Context: ctx, IgnoreIfExists: true}); err != nil {
			return nil, fmt.Errorf("couchbase: create primary index: %w", errors.Join(err, ctx.Err()))
		}
	}
	// Probe the actual query capability without model I/O.
	if err := store.runStatement(ctx, fmt.Sprintf(`SELECT VECTOR_DISTANCE(c.embedding, [1,0], %q) AS distance FROM [{"embedding":[1,0]}] AS c`, config.Similarity), nil, nil); err != nil {
		return nil, fmt.Errorf("couchbase: require native vector distance: %w", err)
	}
	if err := store.runStatement(ctx, "SELECT RAW META(c).id FROM "+store.keyspace+" AS c LIMIT 1", nil, nil); err != nil {
		return nil, fmt.Errorf("couchbase: require queryable collection: %w", err)
	}
	return store, nil
}

// Upsert preflights the entire raw vector batch before individually acknowledged KV writes.
func (s *Store) Upsert(ctx context.Context, batch *vectorstore.Batch) error {
	if err := batch.ValidateFor(s.space); err != nil {
		return err
	}
	payloads := make([][]byte, 0, len(batch.Records))
	ids := make([]string, 0, len(batch.Records))
	for _, r := range batch.Records {
		d := r.Document
		if err := validateKey(d.ID); err != nil {
			return err
		}
		payload, err := encodeStoredDocument(d, r.Values, s.vectors)
		if err != nil {
			return err
		}
		payloads = append(payloads, payload)
		ids = append(ids, d.ID)
	}
	for i, id := range ids {
		if err := ctx.Err(); err != nil {
			return vectorstore.NewWriteError(err, vectorstore.WriteOutcome{Acknowledged: ids[:i], Unattempted: ids[i:]})
		}
		result, err := s.collection.Upsert(id, payloads[i], &gocb.UpsertOptions{Context: ctx, Transcoder: gocb.NewRawJSONTranscoder()})
		if err != nil || result == nil || result.Cas() == 0 {
			if err == nil {
				err = errors.New("couchbase: missing mutation acknowledgment")
			}
			return vectorstore.NewWriteError(errors.Join(err, ctx.Err()), vectorstore.WriteOutcome{Acknowledged: ids[:i], Unconfirmed: ids[i : i+1], Unattempted: ids[i+1:]})
		}
	}
	return nil
}

func (s *Store) QueryByScan(ctx context.Context, request *vectorstore.Query, budget vectorstore.ScanBudget) (_ *vectorstore.SearchResponse, err error) {
	if err = request.ValidateFor(s.space); err != nil {
		return nil, fmt.Errorf("couchbase.Store.QueryByScan: %w", err)
	}
	if err = request.Options.RequireMode(vectorstore.SearchModeSemantic); err != nil {
		return nil, fmt.Errorf("couchbase.Store.QueryByScan: %w", err)
	}
	if err = s.vectors.admit(request.Values); err != nil {
		return nil, err
	}
	meter, err := budget.Begin(ctx)
	if err != nil {
		return nil, err
	}
	defer func() { err = meter.End(err) }()
	ranking := vectorstore.NewRanking(request.Options)
	// The server measures each document in the statement that reads it, so its
	// vector is never read back and every returned fact shares one version.
	columns := fmt.Sprintf("c.content, VECTOR_DISTANCE(c.embedding, $%s, %q) AS distance", vectorParam, s.vectors.similarity)
	params := map[string]any{vectorParam: request.Values, readLimitParam: meter.ReadLimit()}
	err = s.scan(meter, columns, params, request.Options.Filter, func(row scannedRow, doc *document.Document) error {
		if row.Distance == nil {
			return fmt.Errorf("couchbase: document %q has no distance to the query", row.ID)
		}
		return ranking.Add(doc, s.vectors.similarity.score(*row.Distance))
	})
	if err != nil {
		return nil, err
	}
	return ranking.Response()
}

// The named parameters of the statements below; each statement refers to one
// as "$" followed by its name.
const (
	vectorParam    = "vector"
	readLimitParam = "readLimit"
)

// scan visits every document the predicate matches. Each row carries the key and
// the metadata the predicate reads, besides the caller's columns.
func (s *Store) scan(meter *vectorstore.ScanMeter, columns string, params map[string]any, predicate filter.Predicate, visit func(scannedRow, *document.Document) error) error {
	statement := fmt.Sprintf("SELECT META(c).id AS id, c.metadata, %s FROM %s AS c LIMIT $%s", columns, s.keyspace, readLimitParam)
	return s.runStatement(meter.Context(), statement, params, func(raw json.RawMessage) error {
		if err := meter.Charge(int64(len(raw))); err != nil {
			return err
		}
		row, err := decodeScannedRow(raw)
		if err != nil {
			return err
		}
		doc, err := row.document()
		if err != nil {
			return err
		}
		match, err := filter.Match(predicate, doc.Metadata)
		if err != nil {
			return fmt.Errorf("couchbase: evaluate filter for %s: %w", row.ID, err)
		}
		if !match {
			return nil
		}
		return visit(row, doc)
	})
}

func (s *Store) runStatement(ctx context.Context, stmt string, params map[string]any, row func(json.RawMessage) error) (err error) {
	if err = ctx.Err(); err != nil {
		return err
	}
	result, err := s.scope.Query(stmt, &gocb.QueryOptions{Context: ctx, NamedParameters: params, ScanConsistency: gocb.QueryScanConsistencyRequestPlus, UseReplica: gocb.QueryUseReplicaLevelOff, Readonly: true})
	if err != nil {
		return fmt.Errorf("couchbase: query: %w", errors.Join(err, ctx.Err()))
	}
	defer func() { err = errors.Join(err, result.Close()) }()
	for result.Next() {
		if err := ctx.Err(); err != nil {
			return err
		}
		if row != nil {
			var raw json.RawMessage
			if err := result.Row(&raw); err != nil {
				return fmt.Errorf("couchbase: read row: %w", err)
			}
			if err := row(raw); err != nil {
				return err
			}
		}
	}
	if err := result.Err(); err != nil {
		return fmt.Errorf("couchbase: read result: %w", errors.Join(err, ctx.Err()))
	}
	return ctx.Err()
}

// DeleteMatching preflights the entire collection before the first mutation. CAS
// prevents deletion of a replacement that was never evaluated by Core.
func (s *Store) DeleteMatching(ctx context.Context, predicate filter.Predicate, budget vectorstore.ScanBudget) (err error) {
	if err = predicate.Validate(); err != nil {
		return fmt.Errorf("couchbase.Store.DeleteMatching: %w", err)
	}
	meter, err := budget.Begin(ctx)
	if err != nil {
		return err
	}
	defer func() { err = meter.End(err) }()
	ctx = meter.Context()
	var matches []scannedRow
	err = s.scan(meter, "META(c).cas AS cas", map[string]any{readLimitParam: meter.ReadLimit()}, predicate, func(row scannedRow, _ *document.Document) error {
		// The SDK removes unconditionally when it is given no CAS.
		if row.CAS == 0 {
			return fmt.Errorf("couchbase: document %q has no CAS", row.ID)
		}
		matches = append(matches, row)
		return nil
	})
	if err != nil {
		return err
	}
	for _, row := range matches {
		if _, err := s.collection.Remove(row.ID, &gocb.RemoveOptions{Context: ctx, Cas: gocb.Cas(row.CAS)}); err != nil {
			if errors.Is(err, gocb.ErrDocumentNotFound) {
				continue
			}
			return fmt.Errorf("couchbase: remove evaluated version of %s: %w", row.ID, errors.Join(err, ctx.Err()))
		}
	}
	return nil
}

func (s *Store) DeleteIDs(ctx context.Context, ids []string) error {
	ids, err := vectorstore.DistinctIDs(ids)
	if err != nil {
		return err
	}
	for _, id := range ids {
		if err := validateKey(id); err != nil {
			return err
		}
	}
	for _, id := range ids {
		if _, err := s.collection.Remove(id, &gocb.RemoveOptions{Context: ctx}); err != nil {
			if errors.Is(err, gocb.ErrDocumentNotFound) {
				continue
			}
			return fmt.Errorf("couchbase: remove %s: %w", id, errors.Join(err, ctx.Err()))
		}
	}
	return nil
}

func validateKey(id string) error {
	if id == "" || len(id) > maximumCollectionKeyBytes || !utf8.ValidString(id) {
		return fmt.Errorf("couchbase: %w: KV key must contain 1..%d bytes", vectorstore.ErrInvalidDocument, maximumCollectionKeyBytes)
	}
	return nil
}
