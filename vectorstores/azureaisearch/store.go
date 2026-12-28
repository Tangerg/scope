package azureaisearch

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	jsonv2 "encoding/json/v2"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"slices"
	"strings"

	"github.com/Tangerg/scope/core/document"
	"github.com/Tangerg/scope/core/metadata"
	"github.com/Tangerg/scope/core/vectorstore"
	"github.com/Tangerg/scope/core/vectorstore/filter"
	"github.com/Tangerg/scope/httpguard"
)

const (
	Provider                 = "azureaisearch"
	DefaultAPIVersion        = "2024-07-01"
	DefaultIDField           = "id"
	DefaultContentField      = "content"
	DefaultMetadataField     = "scope_metadata"
	DefaultMaxResponseBytes  = int64(16 * 1024 * 1024)
	maximumDocumentsPerBatch = 1000
	maximumResultsPerPage    = 1000
	maximumRequestBytes      = 16 * 1024 * 1024
)

type StoreConfig struct {
	BaseURL       string
	IndexName     string
	APIVersion    string
	IDField       string
	ContentField  string
	MetadataField string
	Space         vectorstore.SpaceID
	// HTTPClient is that of [httpguard.Config]. It is required, because it
	// authenticates the requests.
	HTTPClient       *http.Client
	MaxResponseBytes int64
}

func (s *StoreConfig) applyDefaults() {
	s.APIVersion = cmp.Or(s.APIVersion, DefaultAPIVersion)
	s.IDField = cmp.Or(s.IDField, DefaultIDField)
	s.ContentField = cmp.Or(s.ContentField, DefaultContentField)
	s.MetadataField = cmp.Or(s.MetadataField, DefaultMetadataField)
	s.MaxResponseBytes = cmp.Or(s.MaxResponseBytes, DefaultMaxResponseBytes)
}

func (s StoreConfig) Validate() error {
	s.applyDefaults()
	if _, err := httpguard.ParseOrigin(s.BaseURL); err != nil {
		return errors.New("azureaisearch: BaseURL must be an HTTP service origin")
	}
	if !validIndexName(s.IndexName) {
		return errors.New("azureaisearch: invalid native index name")
	}
	if s.HTTPClient == nil {
		return errors.New("azureaisearch: HTTPClient is required")
	}
	if err := s.Space.Validate(); err != nil {
		return err
	}
	if s.MaxResponseBytes < 0 {
		return errors.New("azureaisearch: MaxResponseBytes must not be negative")
	}
	seen := make(map[string]struct{}, 4)
	for _, field := range []string{s.IDField, s.ContentField, s.Space.StorageKey(), s.MetadataField} {
		if !validFieldName(field) {
			return fmt.Errorf("azureaisearch: invalid native field name %q", field)
		}
		if _, duplicate := seen[field]; duplicate {
			return errors.New("azureaisearch: storage fields must be distinct")
		}
		seen[field] = struct{}{}
	}
	return nil
}

var (
	_ vectorstore.Upserter  = (*Store)(nil)
	_ vectorstore.Querier   = (*Store)(nil)
	_ vectorstore.IDDeleter = (*Store)(nil)
)

type Store struct {
	endpoint         string
	indexName        string
	apiVersion       string
	idField          string
	contentField     string
	embeddingField   string
	metadataField    string
	space            vectorstore.SpaceID
	httpClient       *http.Client
	maxResponseBytes int64
	metric           nativeMetric
	dimensions       int
}

func NewStore(ctx context.Context, config StoreConfig) (*Store, error) {
	config.applyDefaults()
	if err := config.Validate(); err != nil {
		return nil, err
	}
	ownedHTTP, err := httpguard.New(ctx, httpguard.Config{HTTPClient: config.HTTPClient, BaseURL: config.BaseURL})
	if err != nil {
		return nil, err
	}
	store := &Store{
		endpoint: strings.TrimRight(config.BaseURL, "/"), indexName: config.IndexName, apiVersion: config.APIVersion,
		idField: config.IDField, contentField: config.ContentField, embeddingField: config.Space.StorageKey(), metadataField: config.MetadataField,
		space: config.Space, httpClient: ownedHTTP, maxResponseBytes: config.MaxResponseBytes,
	}
	store.metric, store.dimensions, err = store.binding(ctx)
	if err != nil {
		return nil, err
	}
	return store, nil
}

func (s *Store) binding(ctx context.Context) (nativeMetric, int, error) {
	raw, err := s.sendJSON(ctx, http.MethodGet, s.indexPath(""), nil)
	if err != nil {
		return "", 0, fmt.Errorf("azureaisearch: read native index: %w", err)
	}
	var schema indexSchema
	if err = jsonv2.Unmarshal(raw, &schema); err != nil {
		return "", 0, fmt.Errorf("azureaisearch: decode native index: %w", err)
	}
	metric, width, err := schema.bind(s.idField, s.contentField, s.embeddingField, s.metadataField)
	if err != nil {
		return "", 0, errors.Join(vectorstore.ErrIncompatibleSpace, err)
	}
	return metric, width, nil
}

type storedRecord struct {
	id, text, metadata string
}

func (s *Store) readRecord(row metadata.Map) (record storedRecord, err error) {
	if record.id, err = requiredString(row, s.idField, "document key"); err != nil {
		return storedRecord{}, err
	}
	if record.text, err = requiredString(row, s.contentField, "content"); err != nil {
		return storedRecord{}, err
	}
	if record.metadata, err = requiredString(row, s.metadataField, "Core metadata JSON"); err != nil {
		return storedRecord{}, err
	}
	return record, nil
}

func (s storedRecord) size() int64 {
	return int64(len(s.id) + len(s.text) + len(s.metadata))
}

func (s storedRecord) document() (*document.Document, error) {
	doc := &document.Document{ID: s.id, Text: s.text}
	if err := doc.UnmarshalStoredMetadata([]byte(s.metadata)); err != nil {
		return nil, fmt.Errorf("azureaisearch: decode Core metadata: %w", err)
	}
	return doc, nil
}

func requiredString(row metadata.Map, field, label string) (string, error) {
	value, present, err := row.Decode[*string](field)
	if err != nil || !present || value == nil {
		return "", fmt.Errorf("azureaisearch: missing or invalid %s: %w", label, errors.Join(err, vectorstore.ErrInvalidDocument))
	}
	return *value, nil
}

func (s *Store) selectedFields() string {
	return strings.Join([]string{s.idField, s.contentField, s.metadataField}, ",")
}

func (s *Store) Space() vectorstore.SpaceID { return s.space }

func (s *Store) CheckDocument(doc *document.Document) error { return validateID(doc.ID) }

func (s *Store) Upsert(ctx context.Context, batch *vectorstore.Batch) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if err := batch.ValidateFor(s.space); err != nil {
		return err
	}
	actions := make([]indexingAction, 0, len(batch.Records))
	for _, record := range batch.Records {
		doc := record.Document
		if err := validateID(doc.ID); err != nil {
			return err
		}
		raw, err := doc.MarshalStoredMetadata()
		if err != nil {
			return err
		}
		coords, err := vectorstore.Narrow(record.Values, s.dimensions)
		if err != nil {
			return err
		}
		actions = append(actions, indexingAction{operation: actionUpload, id: doc.ID, fields: map[string]any{s.contentField: doc.Text, s.embeddingField: coords, s.metadataField: string(raw)}})
	}
	return s.writeActions(ctx, actions)
}

func (s *Store) CheckOptions(opts vectorstore.SearchOptions) error {
	if err := opts.RequireMode(vectorstore.SearchModeSemantic, vectorstore.SearchModeHybrid); err != nil {
		return err
	}
	if err := opts.RequireResultLimit(maximumResultsPerPage); err != nil {
		return err
	}
	if !opts.Filter.IsZero() {
		return vectorstore.ErrUnsupportedFilter
	}
	return nil
}

func (s *Store) Query(ctx context.Context, request *vectorstore.Query) (*vectorstore.SearchResponse, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if err := request.ValidateFor(s.space); err != nil {
		return nil, err
	}
	if err := s.CheckOptions(request.Options); err != nil {
		return nil, err
	}
	queryVector, err := vectorstore.Narrow(request.Values, s.dimensions)
	if err != nil {
		return nil, err
	}
	body := searchRequest{
		Count: new(false), Top: request.Options.ResultLimit(), Select: s.selectedFields(),
		VectorQueries: []vectorQuery{{Kind: queryKindVector, Vector: queryVector, K: request.Options.ResultLimit(), Fields: s.embeddingField}},
	}
	if request.Options.Mode == vectorstore.SearchModeHybrid {
		body.Search = request.LexicalText
		body.SearchFields = s.contentField
	}
	rows, err := s.searchDocuments(ctx, body)
	if err != nil {
		return nil, err
	}
	ranking := vectorstore.NewRanking(request.Options)
	for _, row := range rows {
		record, err := s.readRecord(row)
		if err != nil {
			return nil, err
		}
		doc, err := record.document()
		if err != nil {
			return nil, err
		}
		score, present, err := row.Decode[*float64](searchScoreField)
		if err != nil || !present || score == nil {
			return nil, fmt.Errorf("azureaisearch: missing or invalid native score: %w", errors.Join(err, vectorstore.ErrInvalidResponse))
		}
		if err := ranking.Add(doc, s.metric.score(*score, request.Options.Mode)); err != nil {
			return nil, err
		}
	}
	return ranking.Response()
}

func (s *Store) DeleteIDs(ctx context.Context, ids []string) error {
	ids, err := vectorstore.DistinctIDs(ids)
	if err != nil {
		return err
	}
	var actions []indexingAction
	for _, id := range ids {
		if err := validateID(id); err != nil {
			return err
		}
		actions = append(actions, indexingAction{operation: actionDelete, id: id})
	}
	return s.writeActions(ctx, actions)
}

func (s *Store) searchPage(ctx context.Context, body any) ([]metadata.Map, map[string]json.RawMessage, error) {
	raw, err := s.sendJSON(ctx, http.MethodPost, s.indexPath(searchDocumentsPath), body)
	if err != nil {
		return nil, nil, fmt.Errorf("azureaisearch: search documents: %w", err)
	}
	var page struct {
		Value          []metadata.Map             `json:"value"`
		NextParameters map[string]json.RawMessage `json:"@search.nextPageParameters"`
	}
	if err = jsonv2.Unmarshal(raw, &page); err != nil {
		return nil, nil, fmt.Errorf("azureaisearch: decode search page: %w", err)
	}
	return page.Value, page.NextParameters, nil
}

func (s *Store) searchDocuments(ctx context.Context, body any) ([]metadata.Map, error) {
	var rows []metadata.Map
	for {
		page, next, err := s.searchPage(ctx, body)
		if err != nil {
			return nil, err
		}
		rows = append(rows, page...)
		if len(next) == 0 {
			return rows, nil
		}
		body = next
	}
}

func (s *Store) writeActions(ctx context.Context, actions []indexingAction) error {
	if len(actions) == 0 {
		return nil
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	prepared := make([]json.RawMessage, 0)
	for batch := range slices.Chunk(actions, maximumDocumentsPerBatch) {
		wire := make([]map[string]any, len(batch))
		for i, action := range batch {
			wire[i] = action.wire(s.idField)
		}
		raw, err := jsonv2.Marshal(indexingRequest{Value: wire})
		if err != nil {
			return err
		}
		if len(raw) > maximumRequestBytes {
			return errors.New("azureaisearch: write request exceeds the native 16 MiB limit")
		}
		prepared = append(prepared, raw)
	}
	path := s.indexPath(indexDocumentsPath)
	ids := actionIDs(actions)
	for offset, group := range prepared {
		start := offset * maximumDocumentsPerBatch
		end := min(start+maximumDocumentsPerBatch, len(actions))
		if err := ctx.Err(); err != nil {
			return vectorstore.NewWriteError(err, vectorstore.WriteOutcome{Acknowledged: ids[:start], Unattempted: ids[start:]})
		}
		raw, err := s.sendJSON(ctx, http.MethodPost, path, group)
		uncertain := func(cause error) error {
			return vectorstore.NewWriteError(cause, vectorstore.WriteOutcome{Acknowledged: ids[:start], Unconfirmed: ids[start:end], Unattempted: ids[end:]})
		}
		if err != nil {
			return uncertain(fmt.Errorf("azureaisearch: index documents: %w", err))
		}
		outcome, err := readIndexingEvidence(raw, actions[start:end])
		if err != nil {
			outcome.Acknowledged = slices.Concat(ids[:start], outcome.Acknowledged)
			outcome.Unattempted = ids[end:]
			return vectorstore.NewWriteError(err, outcome)
		}
	}
	return nil
}

const (
	indexesPath         = "/indexes/"
	searchDocumentsPath = "/docs/search"
	indexDocumentsPath  = "/docs/index"
)

func (s *Store) indexPath(suffix string) string {
	return indexesPath + httpguard.PathSegment(s.indexName) + suffix
}

func (s *Store) sendJSON(ctx context.Context, method, path string, body any) ([]byte, error) {
	var reqBody io.Reader
	if body != nil {
		encoded, err := jsonv2.Marshal(body)
		if err != nil {
			return nil, err
		}
		if len(encoded) > maximumRequestBytes {
			return nil, errors.New("request exceeds the native 16 MiB limit")
		}
		reqBody = bytes.NewReader(encoded)
	}
	address := s.endpoint + path + "?api-version=" + url.QueryEscape(s.apiVersion)
	request, err := http.NewRequestWithContext(ctx, method, address, reqBody)
	if err != nil {
		return nil, err
	}
	request.Header.Set("Content-Type", "application/json")
	request.Header.Set("Accept", "application/json")
	response, err := s.httpClient.Do(request)
	if err != nil {
		return nil, err
	}
	defer response.Body.Close()
	raw, err := io.ReadAll(http.MaxBytesReader(nil, response.Body, s.maxResponseBytes))
	if err != nil {
		return nil, fmt.Errorf("read response: %w", err)
	}
	if response.StatusCode < http.StatusOK || response.StatusCode >= http.StatusMultipleChoices {
		return nil, fmt.Errorf("%s: %w", method, httpguard.NewResponseError(response.StatusCode, response.Header, nil))
	}
	return raw, nil
}

func (s *Store) Scan(ctx context.Context, request vectorstore.ScanRequest) (_ []*document.Document, err error) {
	if err = request.Validate(); err != nil {
		return nil, err
	}
	meter, err := request.Budget.Begin(ctx)
	if err != nil {
		return nil, err
	}
	defer func() { err = meter.End(err) }()
	ctx = meter.Context()
	var found []*document.Document
	last := ""
	for {
		body := searchRequest{Select: s.selectedFields(), Top: min(maximumResultsPerPage, meter.ReadLimit()), OrderBy: s.idField + " asc"}
		if last != "" {
			body.Filter = s.idField + " gt '" + last + "'"
		}
		rows, err := s.searchDocuments(ctx, body)
		if err != nil {
			return nil, err
		}
		if len(rows) == 0 {
			break
		}
		if err := meter.ChargePage(len(rows), 0); err != nil {
			return nil, err
		}
		for _, row := range rows {
			record, err := s.readRecord(row)
			if err != nil {
				return nil, err
			}
			if err = meter.ChargePage(0, record.size()); err != nil {
				return nil, err
			}
			if err = validateID(record.id); err != nil {
				return nil, err
			}
			last = record.id
			doc, err := record.document()
			if err != nil {
				return nil, err
			}
			if err = vectorstore.ValidateDocument(doc); err != nil {
				return nil, err
			}
			ok, err := filter.Match(request.Filter, doc.Metadata)
			if err != nil {
				return nil, err
			}
			if ok {
				found = append(found, doc)
			}
		}
	}
	return found, nil
}
