package neo4j

import (
	"cmp"
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"slices"
	"time"

	sdkneo4j "github.com/neo4j/neo4j-go-driver/v6/neo4j"
	"github.com/samber/lo"

	"github.com/Tangerg/scope/core/document"
	"github.com/Tangerg/scope/core/vectorstore"
	"github.com/Tangerg/scope/core/vectorstore/filter"
)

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

// Driver is implemented by [sdkneo4j.Driver].
type Driver interface {
	NewSession(context.Context, sdkneo4j.SessionConfig) sdkneo4j.Session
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

type StoreConfig struct {
	Driver            Driver
	Database          string
	Label             string
	EmbeddingProperty string
	IDProperty        string
	TextProperty      string
	MetadataProperty  string
	Space             vectorstore.SpaceID
	Dimensions        int
	Similarity        SimilarityFunction
	// InitializeSchema creates the uniqueness constraint if it does not exist.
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

// Neo4j allows only one uniqueness constraint for a label and a property.
func (s *Store) constraintName() string {
	return fmt.Sprintf("scope_%x", sha256.Sum256([]byte(fmt.Sprintf("%q/%q/%q/%d", s.label, s.idProperty, s.space, s.dimensions))))
}

func (s *Store) createConstraint(ctx context.Context) error {
	query := fmt.Sprintf("CREATE CONSTRAINT %s IF NOT EXISTS FOR (n:%s) REQUIRE n.%s IS UNIQUE", quoteIdentifier(s.constraintName()), quoteIdentifier(s.label), quoteIdentifier(s.idProperty))
	_, err := s.transact(ctx, sdkneo4j.AccessModeWrite, func(tx sdkneo4j.ManagedTransaction) (any, error) {
		result, err := tx.Run(ctx, query, nil)
		if err != nil {
			return nil, err
		}
		return result.Consume(ctx)
	})
	return err
}

func (s *Store) verify(ctx context.Context) error {
	_, err := s.transact(ctx, sdkneo4j.AccessModeRead, func(tx sdkneo4j.ManagedTransaction) (any, error) {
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
			return nil, fmt.Errorf("%w: missing uniqueness constraint bound to the requested space and width", vectorstore.ErrIncompatibleSpace)
		}
		return nil, s.requireNativeVector(ctx, tx, []float64{1, 0})
	})
	return err
}

func (s *Store) transact(ctx context.Context, mode sdkneo4j.AccessMode, work sdkneo4j.ManagedTransactionWork) (value any, err error) {
	session := s.driver.NewSession(ctx, sdkneo4j.SessionConfig{AccessMode: mode, DatabaseName: s.database})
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
	if mode == sdkneo4j.AccessModeWrite {
		return session.ExecuteWrite(ctx, work)
	}
	return session.ExecuteRead(ctx, work)
}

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
	id, embedding := quoteIdentifier(s.idProperty), quoteIdentifier(s.embeddingProperty)
	query := fmt.Sprintf("UNWIND $%s AS row MERGE (n:%s {%s: row.%s}) SET n = row RETURN vector.similarity.%s(row.%s, row.%s) AS %s",
		rowsParam, quoteIdentifier(s.label), id, id, s.similarity, embedding, embedding, scoreColumn)
	committing := false
	ack, err := s.transact(ctx, sdkneo4j.AccessModeWrite, func(tx sdkneo4j.ManagedTransaction) (any, error) {
		for batch := range slices.Chunk(rows, transactionBatchSize) {
			if err := requireScores(ctx, tx, query, map[string]any{rowsParam: batch}); err != nil {
				return nil, err
			}
		}
		committing = true
		return true, nil
	})
	if err != nil {
		err = fmt.Errorf("neo4j: upsert: %w", err)
		if ack == true {
			return vectorstore.NewWriteError(err, vectorstore.WriteOutcome{Acknowledged: ids})
		}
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

func column[T sdkneo4j.RecordValue](record *sdkneo4j.Record, name string) (T, error) {
	value, isNull, err := sdkneo4j.GetRecordValue[T](record, name)
	if err == nil && isNull {
		err = errors.New("value is null")
	}
	if err != nil {
		return value, fmt.Errorf("read %s: %w", name, err)
	}
	return value, nil
}

func score(record *sdkneo4j.Record) (vectorstore.Score, error) {
	value, err := column[float64](record, scoreColumn)
	return vectorstore.Score(value), err
}

func (s *Store) requireNativeVector(ctx context.Context, tx sdkneo4j.ManagedTransaction, vector []float64) error {
	query := fmt.Sprintf("RETURN vector.similarity.%s($%s, $%s) AS %s", s.similarity, queryParam, queryParam, scoreColumn)
	return requireScores(ctx, tx, query, map[string]any{queryParam: vector})
}

func requireScores(ctx context.Context, tx sdkneo4j.ManagedTransaction, query string, params map[string]any) error {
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

func decodeDocument(record *sdkneo4j.Record) (*document.Document, error) {
	id, err := column[string](record, idColumn)
	if err != nil {
		return nil, err
	}
	encoded, err := column[string](record, metadataColumn)
	if err != nil {
		return nil, fmt.Errorf("node %q: %w", id, err)
	}
	doc := &document.Document{ID: id}
	if err := doc.UnmarshalStoredMetadata([]byte(encoded)); err != nil {
		return nil, fmt.Errorf("decode metadata for %q: %w", id, err)
	}
	return doc, nil
}

// Neo4j runs a statement at read committed, so a second read of a node can
// return a later version.
func (s *Store) scanStatement(claim, columns string) string {
	return fmt.Sprintf("MATCH (n:%s) WITH n LIMIT $%s%s WITH n, properties(n) AS stored RETURN stored.%s AS %s, stored.%s AS %s, %s",
		quoteIdentifier(s.label), readLimitParam, claim, quoteIdentifier(s.idProperty), idColumn, quoteIdentifier(s.metadataProperty), metadataColumn, columns)
}

func (s *Store) scan(tx sdkneo4j.ManagedTransaction, meter *vectorstore.ScanMeter, statement string, params map[string]any, predicate filter.Predicate, visit func(*sdkneo4j.Record, *document.Document) error) error {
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
			return fmt.Errorf("filter node %q: %w", doc.ID, err)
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
	response, err := s.transact(ctx, sdkneo4j.AccessModeRead, func(tx sdkneo4j.ManagedTransaction) (any, error) {
		if invalid := s.requireNativeVector(ctx, tx, request.Values); invalid != nil {
			return nil, invalid
		}
		// The driver can run this function more than once.
		ranking := vectorstore.NewRanking(request.Options)
		scanErr := s.scan(tx, meter, statement, params, request.Options.Filter, func(record *sdkneo4j.Record, doc *document.Document) error {
			text, textErr := column[string](record, textColumn)
			measured, scoreErr := score(record)
			if rowErr := errors.Join(textErr, scoreErr); rowErr != nil {
				return fmt.Errorf("node %q: %w", doc.ID, rowErr)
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

// A SET that depends on the property it writes locks the node, before it reads
// it, until the transaction ends.
func (s *Store) lockedMatches(tx sdkneo4j.ManagedTransaction, meter *vectorstore.ScanMeter, predicate filter.Predicate, readLimit int) ([]string, error) {
	id := quoteIdentifier(s.idProperty)
	statement := s.scanStatement(fmt.Sprintf(" SET n.%s = n.%s", id, id), "elementId(n) AS "+elementIDColumn)
	var handles []string
	err := s.scan(tx, meter, statement, map[string]any{readLimitParam: readLimit}, predicate, func(record *sdkneo4j.Record, _ *document.Document) error {
		handle, err := column[string](record, elementIDColumn)
		if err != nil {
			return err
		}
		handles = append(handles, handle)
		return nil
	})
	return handles, err
}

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
	_, err = s.transact(ctx, sdkneo4j.AccessModeWrite, func(tx sdkneo4j.ManagedTransaction) (any, error) {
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
	_, err = s.transact(ctx, sdkneo4j.AccessModeWrite, func(tx sdkneo4j.ManagedTransaction) (any, error) {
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
