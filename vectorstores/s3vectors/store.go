package s3vectors

import (
	"context"
	"errors"
	"fmt"
	"slices"

	"github.com/aws/aws-sdk-go-v2/aws"
	sdks3vectors "github.com/aws/aws-sdk-go-v2/service/s3vectors"
	"github.com/aws/aws-sdk-go-v2/service/s3vectors/types"
	"github.com/samber/lo"

	"github.com/Tangerg/scope/core/document"
	"github.com/Tangerg/scope/core/vectorstore"
	"github.com/Tangerg/scope/core/vectorstore/filter"
)

const (
	Provider               = "s3vectors"
	MaxTopK                = 10_000
	MaxResultsPerQueryPage = 100
	MaxVectorsPerWrite     = 500
	maxRequestBytes        = 20 * 1024 * 1024
)

var ErrIncompatibleIndex = errors.New("s3vectors: index is incompatible")

type VectorClient interface {
	GetIndex(context.Context, *sdks3vectors.GetIndexInput, ...func(*sdks3vectors.Options)) (*sdks3vectors.GetIndexOutput, error)
	PutVectors(context.Context, *sdks3vectors.PutVectorsInput, ...func(*sdks3vectors.Options)) (*sdks3vectors.PutVectorsOutput, error)
	QueryVectors(context.Context, *sdks3vectors.QueryVectorsInput, ...func(*sdks3vectors.Options)) (*sdks3vectors.QueryVectorsOutput, error)
	ListVectors(context.Context, *sdks3vectors.ListVectorsInput, ...func(*sdks3vectors.Options)) (*sdks3vectors.ListVectorsOutput, error)
	DeleteVectors(context.Context, *sdks3vectors.DeleteVectorsInput, ...func(*sdks3vectors.Options)) (*sdks3vectors.DeleteVectorsOutput, error)
}

type StoreConfig struct {
	Client           VectorClient
	VectorBucketName string
	IndexName        string
	Space            vectorstore.SpaceID
}

func (s StoreConfig) Validate() error {
	if lo.IsNil(s.Client) {
		return errors.New("s3vectors: Client is required")
	}
	if s.VectorBucketName == "" {
		return errors.New("s3vectors: VectorBucketName is required")
	}
	if s.IndexName == "" {
		return errors.New("s3vectors: IndexName is required")
	}
	return s.Space.Validate()
}

var (
	_ vectorstore.Upserter  = (*Store)(nil)
	_ vectorstore.Querier   = (*Store)(nil)
	_ vectorstore.IDDeleter = (*Store)(nil)
)

type Store struct {
	client           VectorClient
	vectorBucketName string
	indexName        string
	space            vectorstore.SpaceID
	schema           indexSchema
}

func NewStore(ctx context.Context, config StoreConfig) (*Store, error) {
	if err := config.Validate(); err != nil {
		return nil, err
	}
	store := &Store{client: config.Client, vectorBucketName: config.VectorBucketName, indexName: config.IndexName, space: config.Space}
	schema, err := store.readSchema(ctx)
	if err != nil {
		return nil, err
	}
	store.schema = schema
	return store, nil
}

func (s *Store) readSchema(ctx context.Context) (indexSchema, error) {
	output, err := s.client.GetIndex(ctx, &sdks3vectors.GetIndexInput{VectorBucketName: aws.String(s.vectorBucketName), IndexName: aws.String(s.indexName)})
	if err != nil {
		return indexSchema{}, fmt.Errorf("s3vectors: GetIndex: %w", err)
	}
	if output.Index == nil {
		return indexSchema{}, fmt.Errorf("%w: GetIndex returned no index", ErrIncompatibleIndex)
	}
	return newIndexSchema(output.Index, s.space)
}

func (s *Store) Space() vectorstore.SpaceID { return s.space }

func (s *Store) CheckDocument(doc *document.Document) error {
	_, err := encodeDocument(doc, s.schema.maxMetadataBytes)
	return err
}

func (s *Store) Upsert(ctx context.Context, batch *vectorstore.Batch) error {
	if err := batch.ValidateFor(s.space); err != nil {
		return err
	}
	records := make([]types.PutInputVector, len(batch.Records))
	for i, r := range batch.Records {
		if err := ctx.Err(); err != nil {
			return err
		}
		data, err := s.schema.narrow(r.Values)
		if err != nil {
			return err
		}
		md, err := encodeDocument(r.Document, s.schema.maxMetadataBytes)
		if err != nil {
			return err
		}
		records[i] = types.PutInputVector{Key: aws.String(r.Document.ID), Data: &types.VectorDataMemberFloat32{Value: data}, Metadata: md}
	}
	requests, err := newPutBatchPlan(ctx, s.vectorBucketName, s.indexName, records)
	if err != nil {
		return err
	}
	keys := make([]string, len(records))
	for i, v := range records {
		keys[i] = *v.Key
	}
	offset := 0
	for _, req := range requests {
		if _, err := s.client.PutVectors(ctx, req); err != nil {
			return incompleteWrite(keys, offset, len(req.Vectors), err)
		}
		offset += len(req.Vectors)
	}

	return nil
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
	var docs []*document.Document
	pages := sdks3vectors.NewListVectorsPaginator(s.client, &sdks3vectors.ListVectorsInput{
		VectorBucketName: aws.String(s.vectorBucketName),
		IndexName:        aws.String(s.indexName),
		MaxResults:       aws.Int32(int32(min(1000, meter.ReadLimit()))),
		ReturnMetadata:   true,
	})
	for pages.HasMorePages() {
		page, err := pages.NextPage(ctx)
		if err != nil {
			return nil, fmt.Errorf("s3vectors: ListVectors: %w", err)
		}
		for _, row := range page.Vectors {
			record, err := readRecord(row.Key, row.Metadata)
			if err != nil {
				return nil, err
			}
			if err = meter.Charge(record.size()); err != nil {
				return nil, err
			}
			doc, err := record.document()
			if err != nil {
				return nil, err
			}
			if err = vectorstore.ValidateDocument(doc); err != nil {
				return nil, err
			}
			matched, err := filter.Match(request.Filter, doc.Metadata)
			if err != nil {
				return nil, fmt.Errorf("s3vectors: evaluate Core predicate: %w", err)
			}
			if matched {
				docs = append(docs, doc)
			}
		}
	}
	return docs, nil
}

func (s *Store) CheckOptions(opts vectorstore.SearchOptions) error {
	if err := opts.RequireMode(vectorstore.SearchModeSemantic); err != nil {
		return err
	}
	if err := opts.RequireResultLimit(MaxTopK); err != nil {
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
	query, err := s.schema.narrow(request.Values)
	if err != nil {
		return nil, err
	}
	ranking := vectorstore.NewRanking(request.Options)
	pages := sdks3vectors.NewQueryVectorsPaginator(s.client, &sdks3vectors.QueryVectorsInput{
		VectorBucketName: aws.String(s.vectorBucketName),
		IndexName:        aws.String(s.indexName),
		QueryVector:      &types.VectorDataMemberFloat32{Value: query},
		TopK:             aws.Int32(int32(request.Options.ResultLimit())),
		ReturnDistance:   true,
		ReturnMetadata:   true,
	})
	for pages.HasMorePages() {
		page, err := pages.NextPage(ctx)
		if err != nil {
			return nil, fmt.Errorf("s3vectors: QueryVectors: %w", err)
		}
		for _, row := range page.Vectors {
			if err := s.rankRow(ranking, row); err != nil {
				return nil, err
			}
		}
	}
	return ranking.Response()
}

func (s *Store) rankRow(ranking *vectorstore.Ranking, row types.QueryOutputVector) error {
	if row.Distance == nil {
		return errors.New("s3vectors: query result is missing its distance")
	}
	record, err := readRecord(row.Key, row.Metadata)
	if err != nil {
		return err
	}
	doc, err := record.document()
	if err != nil {
		return err
	}
	return ranking.Add(doc, s.schema.score(float64(*row.Distance)))
}

func (s *Store) DeleteIDs(ctx context.Context, ids []string) error {
	keys, err := vectorstore.DistinctIDs(ids)
	if err != nil {
		return err
	}
	for _, id := range keys {
		if err := validateKey(id); err != nil {
			return err
		}
	}
	if len(keys) == 0 {
		return nil
	}
	offset := 0
	for chunk := range slices.Chunk(keys, MaxVectorsPerWrite) {
		if _, err := s.client.DeleteVectors(ctx, &sdks3vectors.DeleteVectorsInput{VectorBucketName: aws.String(s.vectorBucketName), IndexName: aws.String(s.indexName), Keys: chunk}); err != nil {
			return incompleteWrite(keys, offset, len(chunk), fmt.Errorf("s3vectors: DeleteVectors: %w", err))
		}
		offset += len(chunk)
	}
	return nil
}

func incompleteWrite(keys []string, begin, n int, cause error) error {
	return vectorstore.NewWriteError(cause, vectorstore.WriteOutcome{Acknowledged: keys[:begin], Unconfirmed: keys[begin : begin+n], Unattempted: keys[begin+n:]})
}
