package sqlstore

import (
	"cmp"
	"context"
	"database/sql"
	jsonv2 "encoding/json/v2"
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/samber/lo"

	"github.com/Tangerg/scope/core/document"
	"github.com/Tangerg/scope/core/vector"
	"github.com/Tangerg/scope/core/vectorstore"
	"github.com/Tangerg/scope/core/vectorstore/filter"
)

// Table is the native table one configuration names.
type Table interface {
	// Create provisions the table, and any schema it needs, when absent.
	Create(ctx context.Context, dimensions int) error
	// Bind reads the native catalog and describes the table it admits.
	Bind(ctx context.Context) (Binding, error)
}

// Binding is what an admitted table offers for the lifetime of its Store.
type Binding struct {
	Dialect    Dialect
	Dimensions int

	IDBytes int
	// A zero ContentBytes or MetadataBytes leaves that column unbounded.
	ContentBytes  int64
	MetadataBytes int64

	// CheckVector rejects coordinates the native metric cannot measure.
	CheckVector func(vector.Coordinates[float32]) error
	// Score normalizes the native distance.
	Score func(distance float64) vectorstore.Score
	// EncodeRow converts content and metadata to the driver values their
	// columns take. Without one they are sent as they are.
	EncodeRow func(ctx context.Context, content string, metadata []byte) (contentValue, metadataValue any, err error)
}

type StoreConfig struct {
	// Provider names the adapter in errors.
	Provider string
	// DB is borrowed; the host closes it.
	DB    *sql.DB
	Names Names
	Table Table
	Space vectorstore.SpaceID

	CreateDimensions vectorstore.CreateDimensions
}

func (s StoreConfig) Validate() error {
	if s.DB == nil {
		return fmt.Errorf("%s: DB is required", s.Provider)
	}
	if lo.IsNil(s.Table) {
		return fmt.Errorf("%s: Table is required", s.Provider)
	}
	if err := s.Space.Validate(); err != nil {
		return err
	}
	if err := s.CreateDimensions.Validate(); err != nil {
		return fmt.Errorf("%s: CreateDimensions: %w", s.Provider, err)
	}
	if err := s.Names.Validate(); err != nil {
		return fmt.Errorf("%s: %w", s.Provider, err)
	}
	return nil
}

var (
	_ vectorstore.Upserter  = (*Store)(nil)
	_ vectorstore.Querier   = (*Store)(nil)
	_ vectorstore.IDDeleter = (*Store)(nil)
)

// Store implements the Core vector-store capabilities over one native table,
// whose contract it binds at construction.
type Store struct {
	provider string
	db       *sql.DB
	space    vectorstore.SpaceID
	binding  Binding
}

// NewStore creates the table when requested and admits what the native catalog
// declares.
func NewStore(ctx context.Context, config StoreConfig) (*Store, error) {
	if err := config.Validate(); err != nil {
		return nil, err
	}
	if width, creates := config.CreateDimensions.Width(); creates {
		if err := config.Table.Create(ctx, width); err != nil {
			return nil, fmt.Errorf("%s: create store: %w", config.Provider, err)
		}
	}
	binding, err := config.Table.Bind(ctx)
	if err != nil {
		return nil, fmt.Errorf("%s: open store: %w", config.Provider, err)
	}
	if err := config.CreateDimensions.Admit(binding.Dimensions); err != nil {
		return nil, fmt.Errorf("%s: open store: %w", config.Provider, err)
	}
	return &Store{provider: config.Provider, db: config.DB, space: config.Space, binding: binding}, nil
}

func (s *Store) Space() vectorstore.SpaceID { return s.space }

func (s *Store) CheckDocument(doc *document.Document) error {
	_, err := s.encodeMetadata(doc)
	return err
}

// encodeMetadata holds a document to the native limits. The metadata limit
// applies to the stored encoding, so checking it yields the bytes to write.
func (s *Store) encodeMetadata(doc *document.Document) ([]byte, error) {
	if len(doc.ID) > s.binding.IDBytes {
		return nil, fmt.Errorf("%w: document ID exceeds %d bytes", vectorstore.ErrInvalidDocument, s.binding.IDBytes)
	}
	if limit := s.binding.ContentBytes; limit > 0 && int64(len(doc.Text)) > limit {
		return nil, fmt.Errorf("%w: content requires %d bytes; the native column permits %d", vectorstore.ErrInvalidDocument, len(doc.Text), limit)
	}
	encoded, err := doc.MarshalStoredMetadata()
	if err != nil {
		return nil, err
	}
	if limit := s.binding.MetadataBytes; limit > 0 && int64(len(encoded)) > limit {
		return nil, fmt.Errorf("%w: metadata requires %d bytes; the native column permits %d", vectorstore.ErrInvalidDocument, len(encoded), limit)
	}
	return encoded, nil
}

func (s *Store) encodeVector(values vector.Coordinates[float64]) (string, error) {
	if err := vectorstore.RequireWidth(values, s.binding.Dimensions); err != nil {
		return "", err
	}
	narrowed := vector.Coordinates[float32](vector.Float32(values))
	if err := narrowed.Validate(); err != nil {
		return "", fmt.Errorf("%w: %s float32 vector: %w", vectorstore.ErrInvalidRequest, s.provider, err)
	}
	if err := s.binding.CheckVector(narrowed); err != nil {
		return "", fmt.Errorf("%w: %s vector: %w", vectorstore.ErrInvalidRequest, s.provider, err)
	}
	encoded, err := jsonv2.Marshal([]float32(narrowed))
	return string(encoded), err
}

// row holds one record's driver values in the parameter order of Dialect.Upsert.
type row [4]any

func (s *Store) encodeRow(ctx context.Context, record vectorstore.Record) (row, error) {
	metadata, err := s.encodeMetadata(record.Document)
	if err != nil {
		return row{}, err
	}
	encoded, err := s.encodeVector(record.Values)
	if err != nil {
		return row{}, err
	}
	var contentValue, metadataValue any = record.Document.Text, metadata
	if s.binding.EncodeRow != nil {
		if contentValue, metadataValue, err = s.binding.EncodeRow(ctx, record.Document.Text, metadata); err != nil {
			return row{}, err
		}
	}
	return row{[]byte(record.Document.ID), contentValue, metadataValue, encoded}, nil
}

// Upsert admits and encodes the complete batch before submitting any row.
func (s *Store) Upsert(ctx context.Context, batch *vectorstore.Batch) (err error) {
	if err = batch.ValidateFor(s.space); err != nil {
		return err
	}
	if err = ctx.Err(); err != nil {
		return err
	}
	rows := make([]row, len(batch.Records))
	for i, record := range batch.Records {
		if rows[i], err = s.encodeRow(ctx, record); err != nil {
			return err
		}
	}
	stmt, err := s.db.PrepareContext(ctx, s.binding.Dialect.Upsert)
	if err != nil {
		return err
	}
	var acknowledged, attempted int
	defer func() {
		if closeErr := stmt.Close(); closeErr != nil {
			err = errors.Join(err, closeErr)
		}
		if err == nil {
			return
		}
		ids := make([]string, len(batch.Records))
		for i, record := range batch.Records {
			ids[i] = record.Document.ID
		}
		outcome := vectorstore.WriteOutcome{Acknowledged: ids[:acknowledged], Unattempted: ids[attempted:]}
		if attempted > acknowledged {
			outcome.Unconfirmed = ids[acknowledged:attempted]
		}
		err = vectorstore.NewWriteError(err, outcome)
	}()
	for _, values := range rows {
		if err := ctx.Err(); err != nil {
			return err
		}
		attempted++
		if _, err := stmt.ExecContext(ctx, values[:]...); err != nil {
			return err
		}
		acknowledged++
	}
	return nil
}

func (s *Store) CheckOptions(options vectorstore.SearchOptions) error {
	if !options.Filter.IsZero() {
		return vectorstore.ErrUnsupportedFilter
	}
	return options.RequireMode(vectorstore.SearchModeSemantic)
}

func (s *Store) Query(ctx context.Context, q *vectorstore.Query) (*vectorstore.SearchResponse, error) {
	if err := q.ValidateFor(s.space); err != nil {
		return nil, err
	}
	if err := s.CheckOptions(q.Options); err != nil {
		return nil, err
	}
	encoded, err := s.encodeVector(q.Values)
	if err != nil {
		return nil, err
	}
	ranked, err := s.nearest(ctx, s.db, encoded, q.Options, nil)
	if err != nil {
		return nil, err
	}
	return respond(ranked, q.Options)
}

// QueryByScan ranks the matches of each page before reading the next one, so
// only the running result and one page of matches are held.
func (s *Store) QueryByScan(ctx context.Context, q *vectorstore.Query, budget vectorstore.ScanBudget) (*vectorstore.SearchResponse, error) {
	if err := q.ValidateFor(s.space); err != nil {
		return nil, err
	}
	if q.Options.Filter.IsZero() {
		return nil, filter.ErrMissingPredicate
	}
	if err := q.Options.RequireMode(vectorstore.SearchModeSemantic); err != nil {
		return nil, err
	}
	encoded, err := s.encodeVector(q.Values)
	if err != nil {
		return nil, err
	}
	var ranked []candidate
	err = s.scan(ctx, budget, s.binding.Dialect.Ranking, func(source *scan) error {
		for matches, pageErr := range source.pages(q.Options.Filter) {
			if pageErr != nil {
				return pageErr
			}
			nearest, rankErr := s.nearest(source.meter.Context(), source.tx, encoded, q.Options, matches)
			if rankErr != nil {
				return rankErr
			}
			ranked = mergeNearest(ranked, nearest, q.Options.ResultLimit())
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return respond(ranked, q.Options)
}

func respond(ranked []candidate, options vectorstore.SearchOptions) (*vectorstore.SearchResponse, error) {
	response := &vectorstore.SearchResponse{Results: make([]vectorstore.SearchResult, len(ranked))}
	for index, candidate := range ranked {
		response.Results[index] = candidate.result
	}
	if err := response.ValidateFor(options); err != nil {
		return nil, err
	}
	return response, nil
}

// candidate keeps the native distance through the cross-page merge; the public
// score can round distinct distances to the same value.
type candidate struct {
	result   vectorstore.SearchResult
	distance float64
}

// mergeNearest retains at most limit candidates by distance, then binary ID.
func mergeNearest(ranked, page []candidate, limit int) []candidate {
	ranked = append(ranked, page...)
	slices.SortFunc(ranked, func(a, b candidate) int {
		return cmp.Or(cmp.Compare(a.distance, b.distance), strings.Compare(a.result.Document.ID, b.result.Document.ID))
	})
	return slices.Delete(ranked, min(len(ranked), limit), len(ranked))
}

type rowReader interface {
	QueryContext(ctx context.Context, query string, args ...any) (*sql.Rows, error)
}

// nearest ranks the whole table, or only the given matches.
func (s *Store) nearest(ctx context.Context, reader rowReader, encoded string, options vectorstore.SearchOptions, matches []match) (nearest []candidate, err error) {
	args := make([]any, 0, len(matches)+2)
	args = append(args, encoded)
	for _, match := range matches {
		args = append(args, match.id)
	}
	args = append(args, options.ResultLimit())
	rows, err := reader.QueryContext(ctx, s.binding.Dialect.rank(len(matches)), args...)
	if err != nil {
		return nil, fmt.Errorf("%s: rank %s: %w", s.provider, s.binding.Dialect.Names.QualifiedTable(), err)
	}
	defer func() {
		if closeErr := rows.Close(); closeErr != nil {
			err = errors.Join(err, closeErr)
		}
	}()
	for rows.Next() {
		var id, metadata sql.RawBytes
		var content sql.NullString
		var distance float64
		if err := rows.Scan(&id, &content, &metadata, &distance); err != nil {
			return nil, fmt.Errorf("%s: read ranked row: %w", s.provider, err)
		}
		doc := &document.Document{ID: string(id), Text: content.String}
		if err := doc.UnmarshalStoredMetadata(metadata); err != nil {
			return nil, fmt.Errorf("%s: decode metadata of %q: %w", s.provider, doc.ID, err)
		}
		result, err := vectorstore.NewSearchResult(doc, s.binding.Score(distance))
		if err != nil {
			return nil, fmt.Errorf("%s: ranked document %q: %w", s.provider, doc.ID, err)
		}
		if result.Score >= options.MinScore {
			nearest = append(nearest, candidate{result: result, distance: distance})
		}
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("%s: read ranked rows: %w", s.provider, err)
	}
	return nearest, nil
}

// DeleteMatching deletes either every document the predicate selects or none.
func (s *Store) DeleteMatching(ctx context.Context, predicate filter.Predicate, budget vectorstore.ScanBudget) error {
	if err := predicate.Validate(); err != nil {
		return fmt.Errorf("%s: delete matching: %w", s.provider, err)
	}
	return s.scan(ctx, budget, s.binding.Dialect.Deletion, func(source *scan) error {
		var selected [][]match
		for matches, err := range source.pages(predicate) {
			if err != nil {
				return err
			}
			selected = append(selected, matches)
		}
		for _, matches := range selected {
			if err := source.delete(matches); err != nil {
				return err
			}
		}
		return nil
	})
}

func (s *Store) DeleteIDs(ctx context.Context, ids []string) error {
	ids, err := vectorstore.DistinctIDs(ids)
	if err != nil || len(ids) == 0 {
		return err
	}
	args := make([]any, len(ids))
	for index, id := range ids {
		args[index] = []byte(id)
	}
	if _, err := s.db.ExecContext(ctx, s.binding.Dialect.delete(len(ids)), args...); err != nil {
		return fmt.Errorf("%s: delete from %s: %w", s.provider, s.binding.Dialect.Names.QualifiedTable(), err)
	}
	return nil
}

// scan runs work over one snapshot within the budget. It commits only after
// work returns successfully; failure and panic both release the transaction,
// and an independent rollback error stays observable beside the cause.
func (s *Store) scan(ctx context.Context, budget vectorstore.ScanBudget, isolation Isolation, work func(*scan) error) (err error) {
	meter, err := budget.Begin(ctx)
	if err != nil {
		return err
	}
	defer meter.Close()
	ctx = meter.Context()
	tx, err := s.db.BeginTx(ctx, isolation.Options)
	if err != nil {
		return fmt.Errorf("%s: begin scan: %w", s.provider, err)
	}
	defer func() {
		if rollback := tx.Rollback(); rollback != nil && !errors.Is(rollback, sql.ErrTxDone) {
			err = errors.Join(err, fmt.Errorf("%s: roll back scan: %w", s.provider, rollback))
		}
	}()
	for _, statement := range isolation.Statements {
		if _, err := tx.ExecContext(ctx, statement); err != nil {
			return fmt.Errorf("%s: isolate scan: %w", s.provider, err)
		}
	}
	if err := work(&scan{store: s, tx: tx, meter: meter}); err != nil {
		return err
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("%s: commit scan: %w", s.provider, err)
	}
	return nil
}
