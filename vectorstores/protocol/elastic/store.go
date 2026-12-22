package elastic

import (
	"cmp"
	"context"
	"encoding/json/jsontext"
	jsonv2 "encoding/json/v2"
	"errors"
	"fmt"
	"maps"
	"math"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"

	"github.com/samber/lo"

	"github.com/Tangerg/scope/core/document"
	"github.com/Tangerg/scope/core/vector"
	"github.com/Tangerg/scope/core/vectorstore"
	"github.com/Tangerg/scope/core/vectorstore/filter"
	"github.com/Tangerg/scope/httpguard"
)

const (
	DefaultIndexName    = "scope-vector-index"
	DefaultMaxBulkBytes = 5_000_000
)

const (
	maxResultWindowSetting = "index.max_result_window"
	defaultPipelineSetting = "index.default_pipeline"
	finalPipelineSetting   = "index.final_pipeline"
	// PipelineNone is the value of a pipeline setting that runs no pipeline.
	PipelineNone = "_none"
	// Both engines cap native nearest-neighbor k at this value.
	nativeMaximumK = 10000
	// filterBatchSize bounds the candidate IDs of one filtered search.
	filterBatchSize = 512
)

var (
	_ vectorstore.Upserter  = (*Store)(nil)
	_ vectorstore.Querier   = (*Store)(nil)
	_ vectorstore.IDDeleter = (*Store)(nil)
)

type StoreConfig struct {
	Engine  Engine
	Perform func(*http.Request) (*http.Response, error)
	// IndexName names one concrete index, never an alias.
	IndexName string
	Space     vectorstore.SpaceID
	// MaxBulkBytes limits the encoded action/document lines per native write.
	MaxBulkBytes     int
	MaxResponseBytes int64
}

func (s StoreConfig) Validate() error {
	if lo.IsNil(s.Engine) {
		return errors.New("elastic: Engine is required")
	}
	if s.Perform == nil {
		return errors.New("elastic: Perform is required")
	}
	if err := s.Space.Validate(); err != nil {
		return err
	}
	s.applyDefaults()
	if err := s.index().validate(); err != nil {
		return err
	}
	if s.MaxBulkBytes < 0 {
		return errors.New("elastic: MaxBulkBytes must not be negative")
	}
	if s.MaxResponseBytes < 0 || s.MaxResponseBytes == math.MaxInt64 {
		return errors.New("elastic: MaxResponseBytes must allow a bounded response")
	}
	return nil
}

func (s *StoreConfig) applyDefaults() {
	s.IndexName = cmp.Or(s.IndexName, DefaultIndexName)
	s.MaxBulkBytes = cmp.Or(s.MaxBulkBytes, DefaultMaxBulkBytes)
	s.MaxResponseBytes = cmp.Or(s.MaxResponseBytes, DefaultMaxResponseBytes)
}

func (s StoreConfig) index() indexName { return indexName(s.IndexName) }

// Store implements the Core vector-store capabilities over one Host-provisioned
// index. Construction binds the mapping and settings for the lifetime of the
// Store. Reprovisioning the index requires a new Store.
type Store struct {
	client *client
	config StoreConfig
	index  admittedIndex
}

type admittedIndex struct {
	schema       Schema
	resultWindow int
}

// narrow converts coordinates to the precision the index holds.
func (a admittedIndex) narrow(values vector.Coordinates[float64]) (vector.Coordinates[float32], error) {
	if err := vectorstore.RequireWidth(values, a.schema.Dimensions()); err != nil {
		return nil, err
	}
	narrowed := vector.Coordinates[float32](vector.Float32(values))
	return narrowed, narrowed.Validate()
}

// queryVector admits a vector to search the index with.
func (a admittedIndex) queryVector(values vector.Coordinates[float64]) ([]float32, error) {
	narrowed, err := a.narrow(values)
	if err != nil {
		return nil, err
	}
	return narrowed, a.schema.ValidateQueryVector(narrowed)
}

func NewStore(ctx context.Context, config StoreConfig) (*Store, error) {
	if err := config.Validate(); err != nil {
		return nil, err
	}
	config.applyDefaults()
	store := &Store{client: &client{perform: config.Perform, maxResponseBytes: config.MaxResponseBytes}, config: config}
	index, err := store.admit(ctx)
	if err != nil {
		return nil, err
	}
	store.index = index
	return store, nil
}

func (s *Store) admit(ctx context.Context) (admittedIndex, error) {
	raw, err := s.client.read(ctx, call{method: http.MethodGet, path: s.config.index().path(mappingEndpoint), contentType: mediaTypeJSON})
	if err != nil {
		if failure, ok := errors.AsType[*httpguard.ResponseError](err); ok && failure.HTTPStatus() == http.StatusNotFound {
			return admittedIndex{}, fmt.Errorf("%w: %w", ErrIndexMissing, err)
		}
		return admittedIndex{}, err
	}
	var mappings map[string]struct {
		Mappings indexMapping `json:"mappings"`
	}
	if err = jsonv2.Unmarshal(raw, &mappings); err != nil {
		return admittedIndex{}, err
	}
	mapping, exists := mappings[s.config.IndexName]
	if !exists || len(mappings) != 1 {
		return admittedIndex{}, fmt.Errorf("%w: requires one concrete index without aliases", ErrIncompatibleIndex)
	}
	query := url.Values{"flat_settings": {"true"}, "include_defaults": {"true"}, "name": {settingNames(s.config.Engine.SettingNames())}}
	raw, err = s.client.read(ctx, call{method: http.MethodGet, path: s.config.index().path(settingsEndpoint), query: query, contentType: mediaTypeJSON})
	if err != nil {
		return admittedIndex{}, err
	}
	var settings map[string]IndexSettings
	if err = jsonv2.Unmarshal(raw, &settings); err != nil {
		return admittedIndex{}, err
	}
	native, exists := settings[s.config.IndexName]
	if !exists || len(settings) != 1 {
		return admittedIndex{}, fmt.Errorf("%w: settings do not describe the concrete index", ErrIncompatibleIndex)
	}
	if mapping.Mappings.Meta.Space != string(s.config.Space) {
		return admittedIndex{}, vectorstore.ErrIncompatibleSpace
	}
	if err = mapping.Mappings.admitRecordLayout(); err != nil {
		return admittedIndex{}, err
	}
	if err = native.admitIngestPath(); err != nil {
		return admittedIndex{}, err
	}
	schema, err := s.config.Engine.Admit(mapping.Mappings.Properties[EmbeddingField], native)
	if err != nil {
		return admittedIndex{}, err
	}
	if lo.IsNil(schema) {
		return admittedIndex{}, fmt.Errorf("%s: %w: engine did not supply a schema", s.config.Engine.Name(), ErrIncompatibleIndex)
	}
	limit, err := strconv.Atoi(native.Value(maxResultWindowSetting))
	if err != nil || limit <= 0 {
		return admittedIndex{}, fmt.Errorf("%w: invalid native result window", ErrIncompatibleIndex)
	}
	return admittedIndex{schema: schema, resultWindow: min(limit, nativeMaximumK)}, nil
}

func (s *Store) Space() vectorstore.SpaceID { return s.config.Space }

func (s *Store) CheckDocument(doc *document.Document) error { return requireNativeID(doc.ID) }

func (s *Store) Upsert(ctx context.Context, batch *vectorstore.Batch) error {
	if err := batch.ValidateFor(s.config.Space); err != nil {
		return err
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	plan := s.plan(operationIndex)
	for _, r := range batch.Records {
		coords, err := s.index.narrow(r.Values)
		if err != nil {
			return err
		}
		if err = s.index.schema.ValidateIndexedVector(coords); err != nil {
			return err
		}
		facts, err := r.Document.MarshalStoredMetadata()
		if err != nil {
			return err
		}
		record := &StoredDocument{Content: r.Document.Text, MetadataJSON: string(facts), Embedding: coords}
		if err := plan.add(r.Document.ID, nil, record); err != nil {
			return err
		}
	}
	return plan.publish(ctx, s.client)
}

func (s *Store) plan(operation operation) *bulkPlan {
	return &bulkPlan{index: s.config.index(), maxBytes: s.config.MaxBulkBytes, operation: operation}
}

func (s *Store) CheckOptions(options vectorstore.SearchOptions) error {
	if !options.Filter.IsZero() {
		return vectorstore.ErrUnsupportedFilter
	}
	return s.admitOptions(options)
}

// admitOptions holds validated options to what one native kNN search can answer.
func (s *Store) admitOptions(opts vectorstore.SearchOptions) error {
	if err := opts.RequireMode(vectorstore.SearchModeSemantic); err != nil {
		return err
	}
	return opts.RequireResultLimit(s.index.resultWindow)
}

// Query only sends native nearest-neighbor searches; the mapping keeps metadata
// opaque, so a filtered Query is unsupported rather than silently scanned.
func (s *Store) Query(ctx context.Context, q *vectorstore.Query) (*vectorstore.SearchResponse, error) {
	if err := q.ValidateFor(s.config.Space); err != nil {
		return nil, err
	}
	if err := s.CheckOptions(q.Options); err != nil {
		return nil, err
	}
	vector, err := s.index.queryVector(q.Values)
	if err != nil {
		return nil, err
	}
	hits, err := s.search(ctx, Neighbors{Vector: vector, K: q.Options.ResultLimit()})
	if err != nil {
		return nil, err
	}
	return respond(hits, q.Options)
}

// QueryByScan interprets the filter over a budgeted scroll of the whole index,
// then ranks only the selected records.
func (s *Store) QueryByScan(ctx context.Context, q *vectorstore.Query, budget vectorstore.ScanBudget) (*vectorstore.SearchResponse, error) {
	if err := q.ValidateFor(s.config.Space); err != nil {
		return nil, err
	}
	if q.Options.Filter.IsZero() {
		return nil, filter.ErrMissingPredicate
	}
	if err := s.admitOptions(q.Options); err != nil {
		return nil, err
	}
	if err := s.index.schema.CheckFilteredSearch(); err != nil {
		return nil, err
	}
	vector, err := s.index.queryVector(q.Values)
	if err != nil {
		return nil, err
	}
	meter, err := budget.Begin(ctx)
	if err != nil {
		return nil, err
	}
	defer meter.Close()
	matches, err := s.selectMatches(meter, q.Options.Filter)
	if err != nil {
		return nil, err
	}
	var ranked []rankedHit
	for ids := range slices.Chunk(slices.Sorted(maps.Keys(matches)), filterBatchSize) {
		hits, searchErr := s.search(meter.Context(), Neighbors{Vector: vector, K: q.Options.ResultLimit(), Filter: newIDFilter(ids)})
		if searchErr != nil {
			return nil, searchErr
		}
		ranked = append(ranked, hits...)
	}
	return respond(ranked, q.Options)
}

type rankedHit struct {
	result vectorstore.SearchResult
	// native orders results across candidate groups before Core normalization
	// can saturate distinct native scores.
	native float64
}

func respond(ranked []rankedHit, options vectorstore.SearchOptions) (*vectorstore.SearchResponse, error) {
	slices.SortFunc(ranked, func(left, right rankedHit) int {
		return cmp.Or(cmp.Compare(right.native, left.native), strings.Compare(left.result.Document.ID, right.result.Document.ID))
	})
	response := new(vectorstore.SearchResponse)
	for _, hit := range ranked[:min(len(ranked), options.ResultLimit())] {
		if hit.result.Score >= options.MinScore {
			response.Results = append(response.Results, hit.result)
		}
	}
	if err := response.ValidateFor(options); err != nil {
		return nil, err
	}
	return response, nil
}

// searchMembers are the members of every search body: what its response checks
// rely on, and the record fields it returns. No read returns the vector, which
// no result carries and which would dominate every response.
type searchMembers struct {
	Size           int      `json:"size"`
	TrackTotalHits bool     `json:"track_total_hits"`
	StoredFields   []string `json:"stored_fields"`
	Source         []string `json:"_source"`
}

func newSearchMembers(size int, fields ...string) searchMembers {
	return searchMembers{Size: size, TrackTotalHits: true, StoredFields: []string{routingField}, Source: fields}
}

func (s *Store) search(ctx context.Context, neighbors Neighbors) ([]rankedHit, error) {
	clause, err := s.index.schema.NearestClause(neighbors)
	if err != nil {
		return nil, err
	}
	body, err := jsonv2.Marshal(struct {
		searchMembers
		Nearest jsontext.Value `json:",embed"`
	}{searchMembers: newSearchMembers(neighbors.K, ContentField, MetadataField), Nearest: clause})
	if err != nil {
		return nil, err
	}
	raw, err := s.client.read(ctx, call{
		method:      http.MethodPost,
		path:        s.config.index().path(searchEndpoint),
		query:       url.Values{"allow_partial_search_results": {"false"}},
		contentType: mediaTypeJSON,
		body:        body,
	})
	if err != nil {
		return nil, err
	}
	var page SearchResponse
	if err := jsonv2.Unmarshal(raw, &page); err != nil {
		return nil, err
	}
	if err := page.Validate(s.config.IndexName); err != nil {
		return nil, err
	}
	hits := *page.Hits.Hits
	ranked := make([]rankedHit, 0, len(hits))
	for _, hit := range hits {
		doc, err := hit.document()
		if err != nil {
			return nil, err
		}
		if hit.Score == nil || *hit.Score < 0 {
			return nil, s.failure("native hit has no valid score")
		}
		score, err := s.index.schema.Score(*hit.Score)
		if err != nil {
			return nil, err
		}
		result, err := vectorstore.NewSearchResult(doc, score)
		if err != nil {
			return nil, err
		}
		ranked = append(ranked, rankedHit{result: result, native: *hit.Score})
	}
	return ranked, nil
}

func (s *Store) failure(message string) error {
	return fmt.Errorf("%s: %s", s.config.Engine.Name(), message)
}

func (s *Store) DeleteIDs(ctx context.Context, ids []string) error {
	unique, err := vectorstore.DistinctIDs(ids)
	if err != nil || len(unique) == 0 {
		return err
	}
	plan := s.plan(operationDelete)
	plan.absenceCompletes = true
	for _, id := range unique {
		if err := plan.add(id, nil, nil); err != nil {
			return err
		}
	}
	return plan.publish(ctx, s.client)
}

// DeleteMatching completes selection first and deletes each selected record
// only at the version it was selected at; a conflict is an error.
func (s *Store) DeleteMatching(ctx context.Context, predicate filter.Predicate, budget vectorstore.ScanBudget) error {
	if err := predicate.Validate(); err != nil {
		return err
	}
	meter, err := budget.Begin(ctx)
	if err != nil {
		return err
	}
	defer meter.Close()
	matches, err := s.selectMatches(meter, predicate)
	if err != nil {
		return err
	}
	plan := s.plan(operationDelete)
	for _, id := range slices.Sorted(maps.Keys(matches)) {
		held := matches[id]
		if err := plan.add(id, &held, nil); err != nil {
			return err
		}
	}
	return plan.publish(meter.Context(), s.client)
}
