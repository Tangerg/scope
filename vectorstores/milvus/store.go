package milvus

import (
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

// matchingIDs reads the whole collection in ID order.
func (s *Store) matchingIDs(ctx context.Context, predicate filter.Predicate, meter *vectorstore.ScanMeter) ([]string, error) {
	var selected []string
	cursor := ""
	for {
		rows, err := s.client.Query(ctx, sourcePage{collection: s.collectionName, after: cursor})
		if err != nil {
			return nil, err
		}
		records, err := decodeRows(rows, membershipFields)
		if err != nil {
			return nil, err
		}
		if len(records) == 0 {
			return selected, nil
		}
		for _, record := range records {
			if err := meter.Charge(int64(len(record.id)) + int64(len(record.metadata))); err != nil {
				return nil, err
			}
			doc, err := record.document()
			if err != nil {
				return nil, err
			}
			matches, err := filter.Match(predicate, doc.Metadata)
			if err != nil {
				return nil, err
			}
			if matches {
				selected = append(selected, record.id)
			}
		}
		last := records[len(records)-1].id
		if last <= cursor {
			return nil, fmt.Errorf("milvus: scan page after %q did not advance", cursor)
		}
		cursor = last
	}
}

func (s *Store) Space() vectorstore.SpaceID { return s.space }

func (s *Store) CheckDocument(doc *document.Document) error {
	_, err := encodeDocumentMetadata(doc, s.policy)
	return err
}

func (s *Store) Upsert(ctx context.Context, batch *vectorstore.Batch) error {
	if err := batch.ValidateFor(s.space); err != nil {
		return err
	}
	cols, ids, err := encodeColumns(batch.Records, s.policy)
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

func (s *Store) CheckOptions(options vectorstore.SearchOptions) error {
	if !options.Filter.IsZero() {
		return vectorstore.ErrUnsupportedFilter
	}
	return admitOptions(options)
}

// admitOptions holds validated options to what one native search can answer.
func admitOptions(opts vectorstore.SearchOptions) error {
	if err := opts.RequireMode(vectorstore.SearchModeSemantic); err != nil {
		return err
	}
	return opts.RequireResultLimit(nativeMaxTopK)
}

func (s *Store) Query(ctx context.Context, q *vectorstore.Query) (*vectorstore.SearchResponse, error) {
	if err := q.ValidateFor(s.space); err != nil {
		return nil, err
	}
	if err := s.CheckOptions(q.Options); err != nil {
		return nil, err
	}
	return s.rank(ctx, q, nil)
}

func (s *Store) QueryByScan(ctx context.Context, q *vectorstore.Query, budget vectorstore.ScanBudget) (_ *vectorstore.SearchResponse, err error) {
	if err = q.ValidateFor(s.space); err != nil {
		return nil, err
	}
	if q.Options.Filter.IsZero() {
		return nil, filter.ErrMissingPredicate
	}
	if err = admitOptions(q.Options); err != nil {
		return nil, err
	}
	meter, err := budget.Begin(ctx)
	if err != nil {
		return nil, err
	}
	defer func() { err = meter.End(err) }()
	return s.rank(meter.Context(), q, meter)
}

func (s *Store) rank(ctx context.Context, request *vectorstore.Query, meter *vectorstore.ScanMeter) (*vectorstore.SearchResponse, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	query, err := s.policy.vector(request.Values)
	if err != nil {
		return nil, err
	}
	groups, err := s.identityGroups(ctx, request.Options.Filter, meter)
	if err != nil {
		return nil, err
	}
	ranking := vectorstore.NewRanking(request.Options)
	for _, group := range groups {
		if err := s.searchGroup(ctx, ranking, query, group, request.Options.ResultLimit()); err != nil {
			return nil, err
		}
	}
	return ranking.Response()
}

// identityGroups bounds each native search: one unrestricted group without a
// filter, otherwise the selected identities in groups the filter template admits.
func (s *Store) identityGroups(ctx context.Context, predicate filter.Predicate, meter *vectorstore.ScanMeter) ([][]string, error) {
	if predicate.IsZero() {
		return [][]string{nil}, nil
	}
	ids, err := s.matchingIDs(ctx, predicate, meter)
	if err != nil {
		return nil, err
	}
	return slices.Collect(slices.Chunk(ids, identityGroupSize)), nil
}

// searchGroup ranks one identity group natively.
func (s *Store) searchGroup(ctx context.Context, ranking *vectorstore.Ranking, query []float32, ids []string, limit int) error {
	if ids != nil {
		limit = min(limit, len(ids))
	}
	search := milvusclient.NewSearchOption(s.collectionName, limit, []entity.Vector{entity.FloatVector(query)}).
		WithANNSField(fieldVector).WithOutputFields(resultFields...).
		WithConsistencyLevel(entity.ClStrong).
		WithSearchParam(index.MetricTypeKey, string(s.policy.metric))
	if ids != nil {
		search = search.WithFilter(identityFilter).WithTemplateParam(identitiesParam, ids)
	}
	results, err := s.client.Search(ctx, search)
	if err != nil {
		return err
	}
	if len(results) != 1 {
		return errors.New("milvus: search must return exactly one query result")
	}
	rows := results[0]
	records, err := decodeRows(rows, resultFields)
	if err != nil {
		return err
	}
	for position, record := range records {
		doc, err := record.document()
		if err != nil {
			return err
		}
		if err := ranking.Add(doc, s.policy.score(float64(rows.Scores[position]))); err != nil {
			return err
		}
	}
	return nil
}

func (s *Store) DeleteIDs(ctx context.Context, ids []string) error {
	unique, err := vectorstore.DistinctIDs(ids)
	if err != nil || len(unique) == 0 {
		return err
	}
	for _, id := range unique {
		if len(id) > s.policy.idBytes {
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
