package milvus

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"slices"

	"github.com/milvus-io/milvus/client/v3/entity"
	"github.com/milvus-io/milvus/client/v3/index"
	"github.com/milvus-io/milvus/client/v3/milvusclient"
	"google.golang.org/grpc"

	"github.com/Tangerg/scope/core/document"
	"github.com/Tangerg/scope/core/vectorstore"
	"github.com/Tangerg/scope/core/vectorstore/filter"
)

var (
	_ vectorstore.Upserter  = (*Store)(nil)
	_ vectorstore.Querier   = (*Store)(nil)
	_ vectorstore.IDDeleter = (*Store)(nil)
)

type collectionClient interface {
	DescribeCollection(context.Context, milvusclient.DescribeCollectionOption, ...grpc.CallOption) (*entity.Collection, error)
	ListIndexes(context.Context, milvusclient.ListIndexOption, ...grpc.CallOption) ([]string, error)
	DescribeIndex(context.Context, milvusclient.DescribeIndexOption, ...grpc.CallOption) (milvusclient.IndexDescription, error)
	Upsert(context.Context, milvusclient.UpsertOption, ...grpc.CallOption) (milvusclient.UpsertResult, error)
	Search(context.Context, milvusclient.SearchOption, ...grpc.CallOption) ([]milvusclient.ResultSet, error)
	Query(context.Context, milvusclient.QueryOption, ...grpc.CallOption) (milvusclient.ResultSet, error)
	Delete(context.Context, milvusclient.DeleteOption, ...grpc.CallOption) (milvusclient.DeleteResult, error)
}

type Store struct {
	client         collectionClient
	space          vectorstore.SpaceID
	collectionName string
	policy         nativePolicy
}

func NewStore(ctx context.Context, config StoreConfig) (*Store, error) {
	if err := config.Validate(); err != nil {
		return nil, err
	}
	s := &Store{client: config.Client, space: config.Space, collectionName: config.CollectionName}
	policy, err := s.readPolicy(ctx)
	if err != nil {
		return nil, err
	}
	s.policy = policy
	return s, nil
}

func (s *Store) readPolicy(ctx context.Context) (nativePolicy, error) {
	collection, err := s.client.DescribeCollection(ctx, milvusclient.NewDescribeCollectionOption(s.collectionName))
	if err != nil {
		return nativePolicy{}, err
	}
	if collection.Schema.Description != s.space.StorageKey() {
		return nativePolicy{}, fmt.Errorf("%w: incorrect physical space binding", ErrSchemaMismatch)
	}
	policy, err := decodePolicy(collection, s.collectionName)
	if err != nil {
		return nativePolicy{}, err
	}
	names, err := s.client.ListIndexes(ctx, milvusclient.NewListIndexOption(s.collectionName).WithFieldName(fieldVector))
	if err != nil {
		return nativePolicy{}, err
	}
	if len(names) != 1 || names[0] == "" {
		return nativePolicy{}, fmt.Errorf("%w: exactly one named vector index is required", ErrSchemaMismatch)
	}
	description, err := s.client.DescribeIndex(ctx, milvusclient.NewDescribeIndexOption(s.collectionName, names[0]))
	if err != nil {
		return nativePolicy{}, err
	}
	if err = policy.readMetric(description); err != nil {
		return nativePolicy{}, err
	}
	return policy, nil
}

func (s *Store) selectDocuments(ctx context.Context, policy nativePolicy, predicate filter.Predicate, meter *vectorstore.ScanMeter) ([]nativeRecord, error) {
	var selected []nativeRecord
	cursor := ""
	for {
		rows, err := s.client.Query(ctx, sourcePage{collection: s.collectionName, after: cursor})
		if err != nil {
			return nil, err
		}
		records, err := decodeRows(rows, policy)
		if err != nil {
			return nil, err
		}
		if len(records) == 0 {
			return selected, nil
		}
		for _, record := range records {
			if err := meter.Charge(int64(len(record.doc.ID)) + int64(len(record.doc.Text)) + int64(len(record.metadata)) + 4*int64(policy.dimensions)); err != nil {
				return nil, err
			}
			cursor = record.doc.ID
			matches, err := filter.Match(predicate, record.doc.Metadata)
			if err != nil {
				return nil, err
			}
			if matches {
				selected = append(selected, record)
			}
		}
	}
}

func (s *Store) CheckDocuments(ctx context.Context, space vectorstore.SpaceID, docs []*document.Document) error {
	if err := space.Require(s.space); err != nil {
		return err
	}
	if err := vectorstore.ValidateDocuments(docs); err != nil {
		return err
	}
	for _, doc := range docs {
		if doc.Media != nil {
			return vectorstore.ErrInvalidDocument
		}
	}
	_, err := encodeDocuments(docs, s.policy)
	return err
}

func (s *Store) Upsert(ctx context.Context, batch *vectorstore.Batch) error {
	if err := batch.ValidateFor(s.space); err != nil {
		return err
	}
	docs := make([]*document.Document, len(batch.Records))
	values := make([][]float64, len(docs))
	ids := make([]string, len(docs))
	for i, r := range batch.Records {
		if r.Document.Media != nil {
			return vectorstore.ErrInvalidDocument
		}
		docs[i] = r.Document
		values[i] = r.Values
		ids[i] = r.Document.ID
	}
	policy := s.policy
	records, err := encodeDocuments(docs, policy)
	if err != nil {
		return err
	}
	cols, err := encodeColumns(records, values, policy)
	if err != nil {
		return err
	}
	receipt, err := s.client.Upsert(ctx, milvusclient.NewColumnBasedInsertOption(s.collectionName, cols...))
	if err == nil {
		err = checkUpsertReceipt(receipt, ids)
	}
	if err != nil {
		return vectorstore.NewWriteError(err, vectorstore.WriteOutcome{Unconfirmed: ids})
	}
	return nil
}

// The SDK decodes the receipt without comparing it to the submitted records.
func checkUpsertReceipt(receipt milvusclient.UpsertResult, ids []string) error {
	if receipt.UpsertCount != int64(len(ids)) || receipt.IDs.Len() != len(ids) {
		return errors.New("milvus: inconsistent upsert acknowledgment")
	}
	pending := make(map[string]struct{}, len(ids))
	for _, id := range ids {
		pending[id] = struct{}{}
	}
	for position := range ids {
		id, err := receipt.IDs.GetAsString(position)
		if err != nil {
			return fmt.Errorf("milvus: read upsert acknowledgment: %w", err)
		}
		if _, ok := pending[id]; !ok {
			return fmt.Errorf("milvus: unexpected upsert acknowledgment for ID %q", id)
		}
		delete(pending, id)
	}
	return nil
}

func (s *Store) CheckQuery(ctx context.Context, space vectorstore.SpaceID, opts vectorstore.SearchOptions) error {
	if err := space.Require(s.space); err != nil {
		return err
	}
	if err := opts.Validate(); err != nil {
		return err
	}
	if err := admitOptions(opts); err != nil {
		return err
	}
	if opts.Filter != nil {
		return vectorstore.ErrUnsupportedFilter
	}
	return nil
}

// admitOptions holds validated options to what one native search can answer.
func admitOptions(opts vectorstore.SearchOptions) error {
	if err := opts.RequireMode(vectorstore.SearchModeSemantic); err != nil {
		return err
	}
	return opts.RequireResultLimit(nativeMaxTopK)
}

func (s *Store) Query(ctx context.Context, q *vectorstore.Query) (*vectorstore.SearchResponse, error) {
	return s.rank(ctx, q, nil)
}

func (s *Store) QueryByScan(ctx context.Context, q *vectorstore.Query, budget vectorstore.ScanBudget) (*vectorstore.SearchResponse, error) {
	meter, err := budget.Begin(ctx)
	if err != nil {
		return nil, err
	}
	defer meter.Close()
	return s.rank(meter.Context(), q, meter)
}

func (s *Store) rank(ctx context.Context, request *vectorstore.Query, meter *vectorstore.ScanMeter) (*vectorstore.SearchResponse, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if err := request.ValidateFor(s.space); err != nil {
		return nil, err
	}
	if err := admitOptions(request.Options); err != nil {
		return nil, err
	}
	if meter == nil && request.Options.Filter != nil {
		return nil, vectorstore.ErrUnsupportedFilter
	}
	policy := s.policy
	query, err := policy.vector(request.Values)
	if err != nil {
		return nil, err
	}
	groups, err := s.identityGroups(ctx, policy, request.Options.Filter, meter)
	if err != nil {
		return nil, err
	}
	var ranked []rankedDocument
	for _, group := range groups {
		hits, err := s.searchGroup(ctx, policy, query, group, request.Options)
		if err != nil {
			return nil, err
		}
		ranked = append(ranked, hits...)
	}
	slices.SortFunc(ranked, func(left, right rankedDocument) int {
		return cmp.Or(policy.compareRaw(left.raw, right.raw), cmp.Compare(left.result.Document.ID, right.result.Document.ID))
	})
	response := &vectorstore.SearchResponse{}
	for _, hit := range ranked[:min(request.Options.ResultLimit(), len(ranked))] {
		response.Results = append(response.Results, hit.result)
	}
	if err := request.ValidateResponse(response); err != nil {
		return nil, err
	}
	return response, nil
}

// identityGroups bounds each native search: one unrestricted group without a
// filter, otherwise the selected identities in groups the filter template admits.
func (s *Store) identityGroups(ctx context.Context, policy nativePolicy, predicate filter.Predicate, meter *vectorstore.ScanMeter) ([][]string, error) {
	if predicate == nil {
		return [][]string{nil}, nil
	}
	candidates, err := s.selectDocuments(ctx, policy, predicate, meter)
	if err != nil {
		return nil, err
	}
	ids := make([]string, len(candidates))
	for index, record := range candidates {
		ids[index] = record.doc.ID
	}
	return slices.Collect(slices.Chunk(ids, identityGroupSize)), nil
}

// searchGroup ranks one identity group natively and drops hits below the
// minimum score.
func (s *Store) searchGroup(ctx context.Context, policy nativePolicy, query []float32, ids []string, options vectorstore.SearchOptions) ([]rankedDocument, error) {
	limit := options.ResultLimit()
	if ids != nil {
		limit = min(limit, len(ids))
	}
	search := milvusclient.NewSearchOption(s.collectionName, limit, []entity.Vector{entity.FloatVector(query)}).
		WithANNSField(fieldVector).WithOutputFields(documentFields...).
		WithConsistencyLevel(entity.ClStrong).
		WithSearchParam(index.MetricTypeKey, string(policy.metric))
	if ids != nil {
		search = search.WithFilter(identityFilter).WithTemplateParam(identitiesParam, ids)
	}
	results, err := s.client.Search(ctx, search)
	if err != nil {
		return nil, err
	}
	if len(results) != 1 {
		return nil, errors.New("milvus: search must return exactly one query result")
	}
	rows := results[0]
	records, err := decodeRows(rows, policy)
	if err != nil {
		return nil, err
	}
	var ranked []rankedDocument
	for position, record := range records {
		raw := float64(rows.Scores[position])
		result, err := vectorstore.NewSearchResult(record.doc, policy.score(raw))
		if err != nil {
			return nil, err
		}
		if result.Score >= options.MinScore {
			ranked = append(ranked, rankedDocument{result: result, raw: raw})
		}
	}
	return ranked, nil
}

func (s *Store) DeleteIDs(ctx context.Context, ids []string) error {
	unique, err := vectorstore.DistinctIDs(ids)
	if err != nil || len(unique) == 0 {
		return err
	}
	policy := s.policy
	for _, id := range unique {
		if len(id) > policy.idBytes {
			return ErrDocumentIDTooLong
		}
	}
	for start := 0; start < len(unique); start += identityGroupSize {
		group := unique[start:min(start+identityGroupSize, len(unique))]
		result, err := s.client.Delete(ctx, nativeDeletion{collection: s.collectionName, ids: group})
		if err != nil {
			return err
		}
		if result.DeleteCount < 0 || result.DeleteCount > int64(len(group)) {
			return errors.New("milvus: identity deletion acknowledgment is inconsistent")
		}
	}
	return nil
}
