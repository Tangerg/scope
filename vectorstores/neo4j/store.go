package neo4j

import (
	"cmp"
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"slices"
	"time"

	"github.com/neo4j/neo4j-go-driver/v6/neo4j"
	"github.com/samber/lo"

	"github.com/Tangerg/scope/core/document"
	"github.com/Tangerg/scope/core/vectorstore"
	"github.com/Tangerg/scope/core/vectorstore/filter"
)

// Provider is the stable backend name for host-side attribution.
const Provider = "neo4j"

const (
	DefaultLabel             = "Document"
	DefaultEmbeddingProperty = "embedding"
	DefaultIDProperty        = "id"
	DefaultTextProperty      = "text"
	DefaultMetadataProperty  = "metadata"
	transactionBatchSize     = 512
	sessionCloseTimeout      = 10 * time.Second
)

// Driver creates sessions; its connection pool remains owned by the host.
type Driver interface {
	NewSession(context.Context, neo4j.SessionConfig) neo4j.Session
}

type SimilarityFunction string

const (
	SimilarityCosine    SimilarityFunction = "cosine"
	SimilarityEuclidean SimilarityFunction = "euclidean"
)

func (s SimilarityFunction) Valid() bool {
	return s == SimilarityCosine || s == SimilarityEuclidean
}

func (s SimilarityFunction) String() string { return string(s) }

// StoreConfig selects an exclusively owned document label and its four properties.
// Empty property names use their exported defaults. Driver, Dimensions and Space are required.
type StoreConfig struct {
	Driver   Driver
	Database string
	// Every node carrying Label must use this schema.
	Label             string
	EmbeddingProperty string
	IDProperty        string
	TextProperty      string
	// MetadataProperty stores the entire Core JSON map, including null or {}.
	MetadataProperty string
	Space            vectorstore.SpaceID
	Dimensions       int
	Similarity       SimilarityFunction
	// InitializeSchema creates the ID uniqueness constraint. Construction always
	// verifies the actual constraint, including when schema creation is disabled.
	InitializeSchema bool
}

func (s StoreConfig) Validate() error {
	s.applyDefaults()
	if lo.IsNil(s.Driver) {
		return errors.New("neo4j: Driver is required")
	}
	if err := s.Space.Validate(); err != nil {
		return err
	}
	if s.Dimensions < 1 {
		return errors.New("neo4j: positive Dimensions required")
	}
	if !s.Similarity.Valid() {
		return fmt.Errorf("neo4j: unsupported Similarity %q", s.Similarity)
	}
	return s.validateIdentifiers()
}

func (s StoreConfig) validateIdentifiers() error {
	if err := identifier(s.Label).validate("Label"); err != nil {
		return err
	}
	fields := []struct{ name, value string }{
		{"IDProperty", s.IDProperty}, {"TextProperty", s.TextProperty},
		{"EmbeddingProperty", s.EmbeddingProperty}, {"MetadataProperty", s.MetadataProperty},
	}
	seen := make(map[string]string, len(fields))
	for _, field := range fields {
		if err := identifier(field.value).validate(field.name); err != nil {
			return err
		}
		if owner, duplicate := seen[field.value]; duplicate {
			return fmt.Errorf("neo4j: %s and %s both use property %q", owner, field.name, field.value)
		}
		seen[field.value] = field.name
	}
	return nil
}

func (s *StoreConfig) applyDefaults() {
	s.Label = cmp.Or(s.Label, DefaultLabel)
	s.EmbeddingProperty = cmp.Or(s.EmbeddingProperty, DefaultEmbeddingProperty)
	s.IDProperty = cmp.Or(s.IDProperty, DefaultIDProperty)
	s.TextProperty = cmp.Or(s.TextProperty, DefaultTextProperty)
	s.MetadataProperty = cmp.Or(s.MetadataProperty, DefaultMetadataProperty)
	s.Similarity = cmp.Or(s.Similarity, SimilarityCosine)
}

var (
	_ vectorstore.Upserter  = (*Store)(nil)
	_ vectorstore.IDDeleter = (*Store)(nil)
)

// Store projects Core documents onto Neo4j nodes. Core owns filter semantics;
// native transactions own publication and node locks, and Neo4j owns similarity.
type Store struct {
	driver            Driver
	database          string
	label             string
	embeddingProperty string
	idProperty        string
	textProperty      string
	metadataProperty  string
	space             vectorstore.SpaceID
	dimensions        int
	similarity        SimilarityFunction
}

func NewStore(ctx context.Context, config StoreConfig) (*Store, error) {
	config.applyDefaults()
	if err := config.Validate(); err != nil {
		return nil, err
	}
	store := &Store{
		driver: config.Driver, database: config.Database, label: config.Label,
		embeddingProperty: config.EmbeddingProperty, idProperty: config.IDProperty,
		textProperty: config.TextProperty, metadataProperty: config.MetadataProperty,
		space: config.Space, dimensions: config.Dimensions, similarity: config.Similarity,
	}
	if config.InitializeSchema {
		if err := store.createConstraint(ctx); err != nil {
			return nil, fmt.Errorf("neo4j: initialize schema: %w", err)
		}
	}
	if err := store.verify(ctx); err != nil {
		return nil, fmt.Errorf("neo4j: verify schema: %w", err)
	}
	return store, nil
}

// constraintName attests this label's immutable space and width. Neo4j permits
// only one uniqueness constraint per label/property schema, so a pre-existing
// foreign constraint is never silently adopted.
func (s *Store) constraintName() string {
	return fmt.Sprintf("scope_%x", sha256.Sum256([]byte(fmt.Sprintf("%q/%q/%q/%d", s.label, s.idProperty, s.space, s.dimensions))))
}

func (s *Store) createConstraint(ctx context.Context) error {
	query := fmt.Sprintf("CREATE CONSTRAINT %s IF NOT EXISTS FOR (n:%s) REQUIRE n.%s IS UNIQUE", quoteIdentifier(s.constraintName()), quoteIdentifier(s.label), quoteIdentifier(s.idProperty))
	_, err := s.transact(ctx, neo4j.AccessModeWrite, func(tx neo4j.ManagedTransaction) (any, error) {
		result, err := tx.Run(ctx, query, nil)
		if err != nil {
			return nil, err
		}
		return result.Consume(ctx)
	})
	return err
}

func (s *Store) verify(ctx context.Context) error {
	_, err := s.transact(ctx, neo4j.AccessModeRead, func(tx neo4j.ManagedTransaction) (any, error) {
		query := fmt.Sprintf("SHOW NODE UNIQUENESS CONSTRAINTS YIELD name, labelsOrTypes, properties WHERE name = $%s AND labelsOrTypes = [$%s] AND properties = [$%s] RETURN count(*) AS %s", bindingParam, labelParam, propertyParam, countColumn)
		result, err := tx.Run(ctx, query, map[string]any{bindingParam: s.constraintName(), labelParam: s.label, propertyParam: s.idProperty})
		if err != nil {
			return nil, err
		}
		record, err := result.Single(ctx)
		if err != nil {
			return nil, err
		}
		count, err := column[int64](record, countColumn)
		if err != nil {
			return nil, err
		}
		if count != 1 {
			return nil, fmt.Errorf("neo4j: missing uniqueness constraint bound to the requested space and width: %w", vectorstore.ErrIncompatibleSpace)
		}
		// Capability discovery must fail at construction, not on the first search.
		return nil, s.requireNativeVector(ctx, tx, []float64{1, 0})
	})
	return err
}

func (s *Store) transact(ctx context.Context, mode neo4j.AccessMode, work neo4j.ManagedTransactionWork) (value any, err error) {
	session := s.driver.NewSession(ctx, neo4j.SessionConfig{AccessMode: mode, DatabaseName: s.database})
	defer func() {
		closeCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), sessionCloseTimeout)
		defer cancel()
		if err != nil {
			value = nil
		}
		err = errors.Join(err, session.Close(closeCtx))
		if err != nil {
			err = errors.Join(err, ctx.Err())
		}
	}()
	if mode == neo4j.AccessModeWrite {
		return session.ExecuteWrite(ctx, work)
	}
	return session.ExecuteRead(ctx, work)
}

// Upsert validates a single precomputed batch before one database transaction.
func (s *Store) Upsert(ctx context.Context, request *vectorstore.Batch) error {
	if err := request.ValidateFor(s.space); err != nil {
		return err
	}
	if err := vectorstore.RequireWidth(request.Records[0].Values, s.dimensions); err != nil {
		return err
	}
	rows := make([]map[string]any, 0, len(request.Records))
	ids := make([]string, 0, len(request.Records))
	for _, r := range request.Records {
		props, err := s.documentProperties(r.Document, r.Values)
		if err != nil {
			return err
		}
		rows = append(rows, props)
		ids = append(ids, r.Document.ID)
	}
	// The native function owns metric-specific vector validity, including cosine's
	// nonzero norm, so each written vector is measured before the commit.
	id, embedding := quoteIdentifier(s.idProperty), quoteIdentifier(s.embeddingProperty)
	query := fmt.Sprintf("UNWIND $%s AS row MERGE (n:%s {%s: row.%s}) SET n = row RETURN vector.similarity.%s(row.%s, row.%s) AS %s",
		rowsParam, quoteIdentifier(s.label), id, id, s.similarity, embedding, embedding, scoreColumn)
	committing := false
	ack, err := s.transact(ctx, neo4j.AccessModeWrite, func(tx neo4j.ManagedTransaction) (any, error) {
		for batch := range slices.Chunk(rows, transactionBatchSize) {
			if err := requireScores(ctx, tx, query, map[string]any{rowsParam: batch}); err != nil {
				return nil, err
			}
		}
		committing = true
		return true, nil
	})
	if err != nil {
		if ack == true {
			return vectorstore.NewWriteError(err, vectorstore.WriteOutcome{Acknowledged: ids})
		}
		// Every failure before the commit rolled the whole transaction back.
		if committing {
			return vectorstore.NewWriteError(err, vectorstore.WriteOutcome{Unconfirmed: ids})
		}
		return err
	}
	return nil
}

func (s *Store) documentProperties(doc *document.Document, vector []float64) (map[string]any, error) {
	encoded, err := doc.MarshalStoredMetadata()
	if err != nil {
		return nil, fmt.Errorf("neo4j: encode metadata for %q: %w", doc.ID, err)
	}
	return map[string]any{s.idProperty: doc.ID, s.textProperty: doc.Text, s.metadataProperty: string(encoded), s.embeddingProperty: vector}, nil
}

// Cypher parameter names and result columns bind each statement to the Go code
// that supplies or reads them; a statement refers to a parameter as "$" plus
// its name.
const (
	bindingParam    = "binding"
	labelParam      = "label"
	propertyParam   = "property"
	rowsParam       = "rows"
	readLimitParam  = "readLimit"
	queryParam      = "query"
	idsParam        = "ids"
	countColumn     = "count"
	idColumn        = "id"
	textColumn      = "text"
	metadataColumn  = "metadata"
	elementIDColumn = "elementID"
	scoreColumn     = "score"
)

// column reads a result column every stored node supplies.
func column[T neo4j.RecordValue](record *neo4j.Record, name string) (T, error) {
	value, isNull, err := neo4j.GetRecordValue[T](record, name)
	if err == nil && isNull {
		err = errors.New("value is null")
	}
	if err != nil {
		return value, fmt.Errorf("neo4j: read %s: %w", name, err)
	}
	return value, nil
}

func score(record *neo4j.Record) (vectorstore.Score, error) {
	value, err := column[float64](record, scoreColumn)
	return vectorstore.Score(value), err
}

// requireNativeVector rejects a vector the similarity function cannot measure.
func (s *Store) requireNativeVector(ctx context.Context, tx neo4j.ManagedTransaction, vector []float64) error {
	query := fmt.Sprintf("RETURN vector.similarity.%s($%s, $%s) AS %s", s.similarity, queryParam, queryParam, scoreColumn)
	return requireScores(ctx, tx, query, map[string]any{queryParam: vector})
}

func requireScores(ctx context.Context, tx neo4j.ManagedTransaction, query string, params map[string]any) error {
	result, err := tx.Run(ctx, query, params)
	if err != nil {
		return err
	}
	for result.Next(ctx) {
		measured, err := score(result.Record())
		if err != nil {
			return err
		}
		if err := measured.Validate(); err != nil {
			return err
		}
	}
	return result.Err()
}

func decodeDocument(record *neo4j.Record) (*document.Document, error) {
	id, err := column[string](record, idColumn)
	if err != nil {
		return nil, err
	}
	encoded, err := column[string](record, metadataColumn)
	if err != nil {
		return nil, fmt.Errorf("neo4j: node %q: %w", id, err)
	}
	doc := &document.Document{ID: id}
	if err := doc.UnmarshalStoredMetadata([]byte(encoded)); err != nil {
		return nil, fmt.Errorf("neo4j: decode metadata for %q: %w", id, err)
	}
	return doc, nil
}

// scanStatement reads each node's properties once, so every column it returns
// belongs to one version of the node. claim runs before that read.
func (s *Store) scanStatement(claim, columns string) string {
	return fmt.Sprintf("MATCH (n:%s) WITH n LIMIT $%s%s WITH n, properties(n) AS stored RETURN stored.%s AS %s, stored.%s AS %s, %s",
		quoteIdentifier(s.label), readLimitParam, claim, quoteIdentifier(s.idProperty), idColumn, quoteIdentifier(s.metadataProperty), metadataColumn, columns)
}

// scan visits every node the predicate matches, handing over the record for the
// columns its statement adds.
func (s *Store) scan(tx neo4j.ManagedTransaction, meter *vectorstore.ScanMeter, statement string, params map[string]any, predicate filter.Predicate, visit func(*neo4j.Record, *document.Document) error) error {
	ctx := meter.Context()
	result, err := tx.Run(ctx, statement, params)
	if err != nil {
		return err
	}
	for result.Next(ctx) {
		record := result.Record()
		var bytes int64
		for _, value := range record.Values {
			if text, ok := value.(string); ok {
				bytes += int64(len(text))
			}
		}
		if err := meter.Charge(bytes); err != nil {
			return err
		}
		doc, err := decodeDocument(record)
		if err != nil {
			return err
		}
		match, err := filter.Match(predicate, doc.Metadata)
		if err != nil {
			return fmt.Errorf("neo4j: filter node %q: %w", doc.ID, err)
		}
		if !match {
			continue
		}
		if err := visit(record, doc); err != nil {
			return err
		}
	}
	return result.Err()
}

func (s *Store) QueryByScan(ctx context.Context, request *vectorstore.Query, budget vectorstore.ScanBudget) (_ *vectorstore.SearchResponse, err error) {
	if err = request.ValidateFor(s.space); err != nil {
		return nil, fmt.Errorf("neo4j: search: %w", err)
	}
	if err = request.Options.RequireMode(vectorstore.SearchModeSemantic); err != nil {
		return nil, err
	}
	if err = vectorstore.RequireWidth(request.Values, s.dimensions); err != nil {
		return nil, err
	}
	meter, err := budget.Begin(ctx)
	if err != nil {
		return nil, err
	}
	defer func() { err = meter.End(err) }()
	ctx = meter.Context()
	statement := s.scanStatement("", fmt.Sprintf("stored.%s AS %s, vector.similarity.%s(stored.%s, $%s) AS %s",
		quoteIdentifier(s.textProperty), textColumn, s.similarity, quoteIdentifier(s.embeddingProperty), queryParam, scoreColumn))
	params := map[string]any{queryParam: []float64(request.Values), readLimitParam: meter.ReadLimit()}
	response, err := s.transact(ctx, neo4j.AccessModeRead, func(tx neo4j.ManagedTransaction) (any, error) {
		// An empty label measures nothing, yet must not accept an invalid query.
		if invalid := s.requireNativeVector(ctx, tx, request.Values); invalid != nil {
			return nil, invalid
		}
		// The driver may run this function again after a transient failure.
		ranking := vectorstore.NewRanking(request.Options)
		scanErr := s.scan(tx, meter, statement, params, request.Options.Filter, func(record *neo4j.Record, doc *document.Document) error {
			text, textErr := column[string](record, textColumn)
			measured, scoreErr := score(record)
			if rowErr := errors.Join(textErr, scoreErr); rowErr != nil {
				return fmt.Errorf("neo4j: node %q: %w", doc.ID, rowErr)
			}
			doc.Text = text
			return ranking.Add(doc, measured)
		})
		if scanErr != nil {
			return nil, scanErr
		}
		return ranking.Response()
	})
	if err != nil {
		return nil, fmt.Errorf("neo4j: search: %w", err)
	}
	return response.(*vectorstore.SearchResponse), nil
}

// lockedMatches returns the storage handles of every match. A dependent SET
// acquires each node's write lock before its properties are read, and the
// transaction retains that lock through the deletion.
func (s *Store) lockedMatches(tx neo4j.ManagedTransaction, meter *vectorstore.ScanMeter, predicate filter.Predicate, readLimit int) ([]string, error) {
	id := quoteIdentifier(s.idProperty)
	statement := s.scanStatement(fmt.Sprintf(" SET n.%s = n.%s", id, id), "elementId(n) AS "+elementIDColumn)
	var handles []string
	err := s.scan(tx, meter, statement, map[string]any{readLimitParam: readLimit}, predicate, func(record *neo4j.Record, _ *document.Document) error {
		handle, err := column[string](record, elementIDColumn)
		if err != nil {
			return err
		}
		handles = append(handles, handle)
		return nil
	})
	return handles, err
}

// DeleteMatching validates the entire observed collection before any deletion.
// Node write locks prevent an observed match being replaced before deletion.
func (s *Store) DeleteMatching(ctx context.Context, predicate filter.Predicate, budget vectorstore.ScanBudget) (err error) {
	if err = predicate.Validate(); err != nil {
		return fmt.Errorf("neo4j: delete: %w", err)
	}
	meter, err := budget.Begin(ctx)
	if err != nil {
		return err
	}
	defer func() { err = meter.End(err) }()
	ctx = meter.Context()
	_, err = s.transact(ctx, neo4j.AccessModeWrite, func(tx neo4j.ManagedTransaction) (any, error) {
		handles, scanErr := s.lockedMatches(tx, meter, predicate, meter.ReadLimit())
		if scanErr != nil {
			return nil, scanErr
		}
		query := fmt.Sprintf("MATCH (n:%s) WHERE elementId(n) IN $%s DETACH DELETE n", quoteIdentifier(s.label), idsParam)
		for batch := range slices.Chunk(handles, transactionBatchSize) {
			result, runErr := tx.Run(ctx, query, map[string]any{idsParam: batch})
			if runErr != nil {
				return nil, runErr
			}
			if _, consumeErr := result.Consume(ctx); consumeErr != nil {
				return nil, consumeErr
			}
		}
		return nil, nil
	})
	if err != nil {
		return fmt.Errorf("neo4j: delete matches: %w", err)
	}
	return nil
}

func (s *Store) DeleteIDs(ctx context.Context, ids []string) error {
	ids, err := vectorstore.DistinctIDs(ids)
	if err != nil || len(ids) == 0 {
		return err
	}
	query := fmt.Sprintf("MATCH (n:%s) WHERE n.%s IN $%s DETACH DELETE n", quoteIdentifier(s.label), quoteIdentifier(s.idProperty), idsParam)
	_, err = s.transact(ctx, neo4j.AccessModeWrite, func(tx neo4j.ManagedTransaction) (any, error) {
		result, runErr := tx.Run(ctx, query, map[string]any{idsParam: ids})
		if runErr != nil {
			return nil, runErr
		}
		return result.Consume(ctx)
	})
	if err != nil {
		return fmt.Errorf("neo4j: delete IDs: %w", err)
	}
	return nil
}
