package vespa

import (
	"bytes"
	"cmp"
	"context"
	jsonv2 "encoding/json/v2"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"

	"github.com/Tangerg/scope/core/document"
	"github.com/Tangerg/scope/core/metadata"
	"github.com/Tangerg/scope/core/vectorstore"
	"github.com/Tangerg/scope/core/vectorstore/filter"
	"github.com/Tangerg/scope/httpguard"
)

const (
	queryGroupSize = 128
	visitPageSize  = 128
)

var _ vectorstore.Upserter = (*Store)(nil)

type Store struct {
	endpoint         string
	schemaName       string
	namespace        string
	fields           schemaFields
	queryTensorName  string
	rankingProfile   string
	space            vectorstore.SpaceID
	dimensions       int
	httpClient       *http.Client
	maxResponseBytes int64
}

// NewStore performs no I/O. The application package owns its schema and ranking
// profile; Vespa exposes no standard schema API on the Document API endpoint.
func NewStore(ctx context.Context, config StoreConfig) (*Store, error) {
	config.applyDefaults()
	if err := config.Validate(); err != nil {
		return nil, err
	}
	ownedHTTP, err := httpguard.New(ctx, httpguard.Config{RejectRedirects: true, HTTPClient: config.HTTPClient, BaseURL: config.BaseURL})
	if err != nil {
		return nil, err
	}
	return &Store{endpoint: strings.TrimRight(config.BaseURL, "/"), schemaName: config.SchemaName, namespace: config.DocumentNamespace(),
		fields: schemaFields{content: config.ContentField, embedding: config.EmbeddingField}, queryTensorName: config.QueryTensorName,
		rankingProfile: config.RankingProfile, space: config.Space, dimensions: config.Dimensions,
		httpClient: ownedHTTP, maxResponseBytes: cmp.Or(config.MaxResponseBytes, DefaultMaxResponseBytes)}, nil
}

func (s *Store) Upsert(ctx context.Context, batch *vectorstore.Batch) error {
	if err := batch.ValidateFor(s.space); err != nil {
		return err
	}
	records := make([]nativeRecord, 0, len(batch.Records))
	ids := make([]string, 0, len(batch.Records))
	for _, r := range batch.Records {
		record, err := encodeRecord(r, s.dimensions)
		if err != nil {
			return err
		}
		records = append(records, record)
		ids = append(ids, record.id)
	}
	for i, record := range records {
		if err := ctx.Err(); err != nil {
			return vectorstore.NewWriteError(err, vectorstore.WriteOutcome{Acknowledged: ids[:i], Unattempted: ids[i:]})
		}
		fields := map[string]any{s.fields.content: record.content, metadataField: record.metadata, s.fields.embedding: struct {
			Values []float32 `json:"values"`
		}{record.vector}}
		raw, status, err := s.sendJSON(ctx, http.MethodPost, s.documentPath(record.id), struct {
			Fields map[string]any `json:"fields"`
		}{fields})
		if err == nil {
			err = s.mutationAcknowledgment(raw, status, record.id)
		}
		if err != nil {
			return vectorstore.NewWriteError(err, vectorstore.WriteOutcome{Acknowledged: ids[:i], Unconfirmed: ids[i : i+1], Unattempted: ids[i+1:]})
		}
	}
	return nil
}

func (s *Store) QueryByScan(ctx context.Context, request *vectorstore.Query, budget vectorstore.ScanBudget) (*vectorstore.SearchResponse, error) {
	if err := request.ValidateFor(s.space); err != nil {
		return nil, err
	}
	if err := request.Options.RequireMode(vectorstore.SearchModeSemantic); err != nil {
		return nil, err
	}
	narrowed, err := vectorstore.Narrow(request.Values, s.dimensions)
	if err != nil {
		return nil, err
	}
	meter, err := budget.Begin(ctx)
	if err != nil {
		return nil, err
	}
	defer meter.Close()
	selected, err := s.matching(meter, request.Options.Filter)
	if err != nil {
		return nil, err
	}
	ranking := vectorstore.NewRanking(request.Options)
	for group := range slices.Chunk(selected, queryGroupSize) {
		if err := s.rankGroup(ranking, meter, group, narrowed); err != nil {
			return nil, err
		}
	}
	return ranking.Response()
}

// rankGroup ranks one group of selected documents exactly and requires every
// selected identity back.
func (s *Store) rankGroup(ranking *vectorstore.Ranking, meter *vectorstore.ScanMeter, group []member, query []float32) error {
	ids := make([]string, len(group))
	for index, selected := range group {
		literal, err := quoteLiteral(s.nativeID(selected.id))
		if err != nil {
			return err
		}
		ids[index] = literal
	}
	yql := fmt.Sprintf("select %s, %s, %s from %s where {approximate:false,targetHits:%d}nearestNeighbor(%s,%s) and %s in (%s)", s.fields.content, metadataField, nativeIDField, s.schemaName, len(group), s.fields.embedding, s.queryTensorName, identityAttribute, strings.Join(ids, ","))
	hits, err := s.query(meter, searchRequest{
		YQL: yql, Hits: len(group), Ranking: s.rankingProfile, Summary: defaultSummary,
		Inputs: map[string]queryTensor{queryInputName(s.queryTensorName): {Values: query}},
	})
	if err != nil {
		return err
	}
	if len(hits) != len(group) {
		return errors.New("vespa: exact query omitted selected documents; check native visibility and query limits")
	}
	for _, hit := range hits {
		doc, score, err := s.decodeHit(hit)
		if err != nil {
			return err
		}
		if err := ranking.Add(doc, score); err != nil {
			return err
		}
	}
	return nil
}

func (s *Store) decodeHit(hit queryHit) (*document.Document, vectorstore.Score, error) {
	var values [3]string
	for index, name := range []string{nativeIDField, s.fields.content, metadataField} {
		var err error
		if values[index], err = requiredString(hit.Fields, name); err != nil {
			return nil, 0, err
		}
	}
	id, err := s.documentID(values[0])
	if err != nil {
		return nil, 0, err
	}
	if hit.Relevance == nil {
		return nil, 0, fmt.Errorf("vespa: search hit %q lacks relevance", id)
	}
	doc, err := decodeDocument(id, values[1], values[2])
	if err != nil {
		return nil, 0, err
	}
	return doc, vectorstore.Score(*hit.Relevance), nil
}

func (s *Store) DeleteMatching(ctx context.Context, predicate filter.Predicate, budget vectorstore.ScanBudget) error {
	if err := predicate.Validate(); err != nil {
		return err
	}
	meter, err := budget.Begin(ctx)
	if err != nil {
		return err
	}
	defer meter.Close()
	ctx = meter.Context()
	selected, err := s.matching(meter, predicate)
	if err != nil {
		return err
	}
	for _, observed := range selected {
		literal, err := quoteLiteral(observed.metadata)
		if err != nil {
			return err
		}
		parameters := url.Values{"condition": {s.schemaName + "." + metadataField + " == " + literal}}
		raw, status, err := s.sendJSON(ctx, http.MethodDelete, s.documentPath(observed.id)+"?"+parameters.Encode(), nil)
		if err != nil {
			return err
		}
		if status == http.StatusPreconditionFailed {
			continue
		}
		if err := s.mutationAcknowledgment(raw, status, observed.id); err != nil {
			return err
		}
	}
	return nil
}

// matching visits the whole namespace and returns the documents that satisfy the
// predicate, or all of them when it is zero.
func (s *Store) matching(meter *vectorstore.ScanMeter, predicate filter.Predicate) ([]member, error) {
	var selected []member
	parameters := url.Values{"fieldSet": {s.schemaName + ":" + metadataField}, "wantedDocumentCount": {strconv.Itoa(visitPageSize)}}
	for {
		raw, status, err := s.wire(meter.Context(), http.MethodGet, s.documentPath("")+"?"+parameters.Encode(), nil, meter)
		if err != nil {
			return nil, err
		}
		if status != http.StatusOK {
			return nil, fmt.Errorf("vespa: visit status %d", status)
		}
		var response visitResponse
		if err := jsonv2.Unmarshal(raw, &response); err != nil {
			return nil, err
		}
		if err := meter.ChargePage(len(response.Documents), 0); err != nil {
			return nil, err
		}
		for _, item := range response.Documents {
			id, err := s.documentID(item.ID)
			if err != nil {
				return nil, err
			}
			facts, err := requiredString(item.Fields, metadataField)
			if err != nil {
				return nil, err
			}
			doc, err := decodeDocument(id, "", facts)
			if err != nil {
				return nil, err
			}
			matches, err := filter.Match(predicate, doc.Metadata)
			if err != nil {
				return nil, err
			}
			if matches {
				selected = append(selected, member{id: id, metadata: facts})
			}
		}
		if response.Continuation == "" {
			return selected, nil
		}
		parameters.Set("continuation", response.Continuation)
	}
}

// searchRequest is the Vespa Query API body. Each query tensor travels as its
// own input.query(<name>) member beside the fixed members.
type searchRequest struct {
	YQL     string                 `json:"yql"`
	Hits    int                    `json:"hits"`
	Ranking string                 `json:"ranking,omitempty"`
	Summary string                 `json:"presentation.summary"`
	Inputs  map[string]queryTensor `json:",embed"`
}

type queryTensor struct {
	Values []float32 `json:"values"`
}

func queryInputName(tensor string) string { return "input.query(" + tensor + ")" }

func (s *Store) query(meter *vectorstore.ScanMeter, body searchRequest) ([]queryHit, error) {
	raw, status, err := s.wire(meter.Context(), http.MethodPost, "/search/", body, meter)
	if err != nil {
		return nil, err
	}
	if status != http.StatusOK {
		return nil, fmt.Errorf("vespa: search status %d", status)
	}
	var response queryResponse
	if err := jsonv2.Unmarshal(raw, &response); err != nil {
		return nil, err
	}
	if len(response.Root.Errors) != 0 {
		return nil, fmt.Errorf("vespa: search errors: %v", response.Root.Errors)
	}
	coverage := response.Root.Coverage
	if coverage == nil {
		return nil, errors.New("vespa: search is missing coverage")
	}
	if !coverage.Full || coverage.Coverage != 100 {
		return nil, fmt.Errorf("vespa: search evaluated %d%% of the corpus (full=%t)", coverage.Coverage, coverage.Full)
	}
	for cause, degraded := range coverage.Degraded {
		if degraded {
			return nil, fmt.Errorf("vespa: search reports degraded coverage: %s", cause)
		}
	}
	return response.Root.Children, nil
}

func (s *Store) sendJSON(ctx context.Context, method, path string, body any) ([]byte, int, error) {
	return s.wire(ctx, method, path, body, nil)
}

func (s *Store) wire(ctx context.Context, method, path string, body any, meter *vectorstore.ScanMeter) ([]byte, int, error) {
	maximum := cmp.Or(s.maxResponseBytes, DefaultMaxResponseBytes)
	if meter != nil {
		maximum = min(maximum, meter.RemainingBytes())
		if maximum == 0 {
			return nil, 0, vectorstore.ErrScanBudget
		}
	}
	var reader io.Reader
	if body != nil {
		encoded, err := jsonv2.Marshal(body)
		if err != nil {
			return nil, 0, err
		}
		reader = bytes.NewReader(encoded)
	}
	request, err := http.NewRequestWithContext(ctx, method, s.endpoint+path, reader)
	if err != nil {
		return nil, 0, err
	}
	request.Header.Set("Content-Type", "application/json")
	request.Header.Set("Accept", "application/json")
	response, err := s.httpClient.Do(request)
	if err != nil {
		return nil, 0, err
	}
	defer response.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(response.Body, maximum+1))
	if err != nil {
		return nil, 0, err
	}
	if meter != nil {
		if err := meter.ChargePage(0, int64(len(raw))); err != nil {
			return nil, 0, err
		}
	}
	if int64(len(raw)) > maximum {
		return nil, 0, fmt.Errorf("vespa: response exceeds %d-byte limit", maximum)
	}
	if response.StatusCode != http.StatusOK && (method != http.MethodDelete || response.StatusCode != http.StatusPreconditionFailed) {
		return nil, 0, fmt.Errorf("vespa: %s: %w", method, httpguard.NewResponseError(response.StatusCode, response.Header))
	}
	return raw, response.StatusCode, nil
}

func (s *Store) mutationAcknowledgment(raw []byte, status int, id string) error {
	if status != http.StatusOK {
		return fmt.Errorf("vespa: mutation status %d", status)
	}
	var response struct {
		ID string `json:"id"`
	}
	if err := jsonv2.Unmarshal(raw, &response); err != nil {
		return err
	}
	if response.ID != s.nativeID(id) {
		return errors.New("vespa: mutation did not acknowledge the requested native identity")
	}
	return nil
}

func (s *Store) nativeID(id string) string {
	return "id:" + s.namespace + ":" + s.schemaName + "::" + id
}

func (s *Store) documentPath(id string) string {
	return "/document/v1/" + httpguard.PathSegment(s.namespace) + "/" + httpguard.PathSegment(s.schemaName) + "/docid/" + httpguard.PathSegment(id)
}

func (s *Store) documentID(raw string) (string, error) {
	id, present := strings.CutPrefix(raw, s.nativeID(""))
	if !present || id == "" {
		return "", fmt.Errorf("vespa: document %q is outside the configured native identity scope", raw)
	}
	if err := validateText(id); err != nil {
		return "", err
	}
	return id, nil
}

type visitDocument struct {
	ID     string       `json:"id"`
	Fields metadata.Map `json:"fields"`
}

type visitResponse struct {
	Documents    []visitDocument `json:"documents"`
	Continuation string          `json:"continuation"`
}

type queryHit struct {
	Relevance *float64     `json:"relevance"`
	Fields    metadata.Map `json:"fields"`
}

type queryResponse struct {
	Root struct {
		Errors   []queryError   `json:"errors"`
		Coverage *queryCoverage `json:"coverage"`
		Children []queryHit     `json:"children"`
	} `json:"root"`
}

type queryError struct {
	Code    int    `json:"code"`
	Summary string `json:"summary"`
	Message string `json:"message"`
}

type queryCoverage struct {
	Coverage int             `json:"coverage"`
	Full     bool            `json:"full"`
	Degraded map[string]bool `json:"degraded"`
}
