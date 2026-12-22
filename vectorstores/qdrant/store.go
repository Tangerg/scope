package qdrant

import (
	"context"
	"fmt"
	"slices"

	qdrantclient "github.com/qdrant/go-client/qdrant"

	"github.com/Tangerg/scope/core/document"
	"github.com/Tangerg/scope/core/vectorstore"
	"github.com/Tangerg/scope/core/vectorstore/filter"
)

var (
	_ vectorstore.Upserter      = (*Store)(nil)
	_ vectorstore.Querier       = (*Store)(nil)
	_ vectorstore.FilterDeleter = (*Store)(nil)
	_ vectorstore.IDDeleter     = (*Store)(nil)
)

type Store struct {
	client         APIClient
	space          vectorstore.SpaceID
	collectionName string
	schema         nativeSchema
}

func NewStore(ctx context.Context, config StoreConfig) (*Store, error) {
	if err := config.Validate(); err != nil {
		return nil, err
	}
	collections, err := config.Client.ListCollections(ctx)
	if err != nil {
		return nil, err
	}
	if !slices.Contains(collections, config.CollectionName) {
		return nil, fmt.Errorf("%w: concrete collection is missing; aliases are not accepted", ErrIncompatibleCollection)
	}
	store := &Store{client: config.Client, collectionName: config.CollectionName, space: config.Space}
	store.schema, err = store.readSchema(ctx)
	if err != nil {
		return nil, err
	}
	return store, nil
}

func (s *Store) readSchema(ctx context.Context) (nativeSchema, error) {
	info, err := s.client.GetCollectionInfo(ctx, s.collectionName)
	if err != nil {
		return nativeSchema{}, err
	}
	if info.GetConfig().GetMetadata()[SpaceMetadataKey].GetStringValue() != string(s.space) {
		return nativeSchema{}, fmt.Errorf("%w: collection does not declare %q", vectorstore.ErrIncompatibleSpace, s.space)
	}
	var schema nativeSchema
	err = schema.read(info)
	return schema, err
}

func (s *Store) Space() vectorstore.SpaceID { return s.space }

func (s *Store) CheckDocument(doc *document.Document) error {
	_, err := encodeRecord(doc)
	return err
}

func (s *Store) Upsert(ctx context.Context, batch *vectorstore.Batch) error {
	if err := batch.ValidateFor(s.space); err != nil {
		return err
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	req := &qdrantclient.UpsertPoints{CollectionName: s.collectionName, Wait: new(true)}
	for _, record := range batch.Records {
		point, err := encodeRecord(record.Document)
		if err != nil {
			return err
		}
		values, err := vectorstore.Narrow(record.Values, s.schema.dimensions)
		if err != nil {
			return err
		}
		point.Vectors = qdrantclient.NewVectorsDense(values)
		req.Points = append(req.Points, point)
	}
	result, err := s.client.Upsert(ctx, req)
	if err == nil {
		err = requireAppliedUpdate(result, "upsert")
	}
	if err != nil {
		ids := make([]string, len(batch.Records))
		for i, r := range batch.Records {
			ids[i] = r.Document.ID
		}
		if result.GetStatus() == qdrantclient.UpdateStatus_ClockRejected {
			return vectorstore.NewWriteError(err, vectorstore.WriteOutcome{Rejected: ids})
		}
		return vectorstore.NewWriteError(err, vectorstore.WriteOutcome{Unconfirmed: ids})
	}
	return nil
}

func (s *Store) CheckOptions(options vectorstore.SearchOptions) error {
	if err := options.RequireMode(vectorstore.SearchModeSemantic); err != nil {
		return err
	}
	_, err := nativeFilter(options.Filter)
	return err
}

func (s *Store) Query(ctx context.Context, request *vectorstore.Query) (*vectorstore.SearchResponse, error) {
	if err := request.ValidateFor(s.space); err != nil {
		return nil, err
	}
	if err := request.Options.RequireMode(vectorstore.SearchModeSemantic); err != nil {
		return nil, err
	}
	where, err := nativeFilter(request.Options.Filter)
	if err != nil {
		return nil, err
	}
	query, err := vectorstore.Narrow(request.Values, s.schema.dimensions)
	if err != nil {
		return nil, err
	}
	native := &qdrantclient.QueryPoints{CollectionName: s.collectionName, Limit: new(uint64(request.Options.ResultLimit())), WithPayload: qdrantclient.NewWithPayloadInclude(contentField, metadataField), Query: qdrantclient.NewQueryDense(query), Filter: where}
	hits, err := s.client.Query(ctx, native)
	if err != nil {
		return nil, err
	}
	ranking := vectorstore.NewRanking(request.Options)
	for _, hit := range hits {
		doc, err := decodePoint(hit.Id, hit.Payload)
		if err != nil {
			return nil, err
		}
		if err := ranking.Add(doc, s.schema.score(float64(hit.Score))); err != nil {
			return nil, err
		}
	}
	return ranking.Response()
}

func (s *Store) DeleteWhere(ctx context.Context, predicate filter.Predicate) error {
	if err := predicate.Validate(); err != nil {
		return err
	}
	where, err := nativeFilter(predicate)
	if err != nil {
		return err
	}
	result, err := s.client.Delete(ctx, s.buildDeletePoints(qdrantclient.NewPointsSelectorFilter(where)))
	if err != nil {
		return err
	}
	return requireAppliedUpdate(result, "conditional delete")
}

func (s *Store) DeleteIDs(ctx context.Context, ids []string) error {
	ids, err := vectorstore.DistinctIDs(ids)
	if err != nil {
		return err
	}
	var points []*qdrantclient.PointId
	for _, id := range ids {
		point, parseErr := parsePointID(id)
		if parseErr != nil {
			return parseErr
		}
		points = append(points, point)
	}
	if len(points) == 0 {
		return nil
	}
	result, err := s.client.Delete(ctx, s.buildDeletePoints(qdrantclient.NewPointsSelector(points...)))
	if err != nil {
		return err
	}
	return requireAppliedUpdate(result, "delete by ID")
}

func (s *Store) buildDeletePoints(selector *qdrantclient.PointsSelector) *qdrantclient.DeletePoints {
	return &qdrantclient.DeletePoints{CollectionName: s.collectionName, Wait: new(true), Points: selector}
}

func requireAppliedUpdate(result *qdrantclient.UpdateResult, operation string) error {
	if result == nil || result.Status != qdrantclient.UpdateStatus_Completed {
		return fmt.Errorf("qdrant: %s did not complete: %s", operation, result.GetStatus())
	}
	return nil
}
