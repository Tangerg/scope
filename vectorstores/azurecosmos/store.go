package azurecosmos

import (
	"context"
	jsonv2 "encoding/json/v2"
	"errors"
	"fmt"
	"net/http"
	"unicode/utf8"

	"github.com/Azure/azure-sdk-for-go/sdk/azcore"
	"github.com/Azure/azure-sdk-for-go/sdk/data/azcosmos"

	"github.com/Tangerg/scope/core/document"
	"github.com/Tangerg/scope/core/vectorstore"
	"github.com/Tangerg/scope/core/vectorstore/filter"
)

// Provider is the stable backend name for host-side attribution.
const Provider = "azurecosmos"

var ErrIncompatibleContainer = errors.New("azurecosmos: container is incompatible")

type StoreConfig struct {
	Container    *azcosmos.ContainerClient
	PartitionKey string
	Space        vectorstore.SpaceID
}

// physicalPartition is an actual Cosmos routing key; the prefix is fixed-width,
// so logical keys cannot escape their vector space by containing a delimiter.
func (s StoreConfig) physicalPartition() string { return s.Space.StorageKey() + ":" + s.PartitionKey }

func (s StoreConfig) Validate() error {
	if s.Container == nil {
		return errors.New("azurecosmos: Container is required")
	}
	if s.PartitionKey == "" || !utf8.ValidString(s.PartitionKey) || len(s.PartitionKey) > partitionKeyV2MaxBytes {
		return fmt.Errorf("azurecosmos: PartitionKey must contain 1 to %d valid UTF-8 bytes", partitionKeyV2MaxBytes)
	}
	return s.Space.Validate()
}

var (
	_ vectorstore.Upserter  = (*Store)(nil)
	_ vectorstore.Querier   = (*Store)(nil)
	_ vectorstore.IDDeleter = (*Store)(nil)
)

type Store struct {
	container    *azcosmos.ContainerClient
	partitionKey string
	space        vectorstore.SpaceID
	schema       containerSchema
}

func NewStore(ctx context.Context, config StoreConfig) (*Store, error) {
	if err := config.Validate(); err != nil {
		return nil, err
	}
	s := &Store{container: config.Container, space: config.Space, partitionKey: config.physicalPartition()}
	schema, err := s.binding(ctx)
	if err != nil {
		return nil, err
	}
	s.schema = schema
	return s, nil
}

func (s *Store) binding(ctx context.Context) (containerSchema, error) {
	response, err := s.container.Read(ctx, nil)
	if err != nil {
		return containerSchema{}, fmt.Errorf("azurecosmos: read container: %w", err)
	}
	return newContainerSchema(response.ContainerProperties, s.container.ID(), s.partitionKey)
}

func (s *Store) Space() vectorstore.SpaceID { return s.space }

func (s *Store) CheckDocument(doc *document.Document) error {
	_, err := encodeDocument(doc, s.partitionKey)
	return err
}

func (s *Store) Upsert(ctx context.Context, batch *vectorstore.Batch) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if err := batch.ValidateFor(s.space); err != nil {
		return err
	}
	ids := make([]string, len(batch.Records))
	bodies := make([][]byte, len(ids))
	for i, r := range batch.Records {
		rec, err := encodeDocument(r.Document, s.partitionKey)
		if err != nil {
			return err
		}
		v, err := s.schema.narrow(r.Values)
		if err != nil {
			return err
		}
		rec.Embedding = v
		bodies[i], err = rec.marshal()
		if err != nil {
			return err
		}
		ids[i] = r.Document.ID
	}
	return s.writeItems(ctx, ids, func(i int) error {
		_, err := s.container.UpsertItem(ctx, azcosmos.NewPartitionKeyString(s.partitionKey), bodies[i], nil)
		return err
	})
}

// writeItems records exactly which single-item requests were issued. A server
// timeout or lost response cannot determine whether the current item changed.
func (s *Store) writeItems(ctx context.Context, ids []string, write func(int) error) error {
	for i, id := range ids {
		if err := ctx.Err(); err != nil {
			return vectorstore.NewWriteError(err, vectorstore.WriteOutcome{Acknowledged: ids[:i], Unattempted: ids[i:]})
		}
		if err := write(i); err != nil {
			outcome := vectorstore.WriteOutcome{Acknowledged: ids[:i], Unconfirmed: []string{id}, Unattempted: ids[i+1:]}
			var response *azcore.ResponseError
			if errors.As(err, &response) {
				switch response.StatusCode {
				case http.StatusBadRequest, http.StatusUnauthorized, http.StatusForbidden, http.StatusNotFound, http.StatusConflict, http.StatusPreconditionFailed, http.StatusRequestEntityTooLarge, http.StatusTooManyRequests:
					outcome.Rejected, outcome.Unconfirmed = outcome.Unconfirmed, nil
				}
			}
			return vectorstore.NewWriteError(err, outcome)
		}
	}
	return nil
}

func (s *Store) DeleteIDs(ctx context.Context, ids []string) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	keys, err := vectorstore.DistinctIDs(ids)
	if err != nil {
		return err
	}
	for _, id := range keys {
		if err := validateID(id); err != nil {
			return err
		}
	}
	if len(keys) == 0 {
		return nil
	}
	return s.writeItems(ctx, keys, func(i int) error {
		_, err := s.container.DeleteItem(ctx, azcosmos.NewPartitionKeyString(s.partitionKey), keys[i], nil)
		var response *azcore.ResponseError
		if errors.As(err, &response) && response.StatusCode == http.StatusNotFound {
			return nil
		}
		return err
	})
}

func (s *Store) query(ctx context.Context, query string, parameters []azcosmos.QueryParameter, visit func([]byte) error) error {
	pager := s.container.NewQueryItemsPager(query, azcosmos.NewPartitionKeyString(s.partitionKey), &azcosmos.QueryOptions{QueryParameters: parameters})
	for pager.More() {
		page, err := pager.NextPage(ctx)
		if err != nil {
			return fmt.Errorf("azurecosmos: query items: %w", err)
		}
		for _, raw := range page.Items {
			if err = visit(raw); err != nil {
				return err
			}
		}
	}
	return nil
}

func (s *Store) CheckOptions(opts vectorstore.SearchOptions) error {
	if err := opts.RequireMode(vectorstore.SearchModeSemantic); err != nil {
		return err
	}
	if !opts.Filter.IsZero() {
		return vectorstore.ErrUnsupportedFilter
	}
	return nil
}

// The parameters of the ranked query; the statement refers to each by name.
const (
	queryVectorParam = "@queryVec"
	topKParam        = "@topK"
)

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
	queryVector, err := s.schema.narrow(request.Values)
	if err != nil {
		return nil, err
	}
	ranking := vectorstore.NewRanking(request.Options)
	parameters := []azcosmos.QueryParameter{{Name: queryVectorParam, Value: queryVector}, {Name: topKParam, Value: request.Options.ResultLimit()}}
	distance := "VectorDistance(c.embedding, " + queryVectorParam + ")"
	sql := "SELECT TOP " + topKParam + " " + documentProjection + ", " + distance + " AS score FROM c ORDER BY " + distance
	queryErr := s.query(ctx, sql, parameters, func(raw []byte) error {
		var item projectedItem
		if decodeErr := jsonv2.Unmarshal(raw, &item); decodeErr != nil {
			return decodeErr
		}
		if item.Score == nil {
			return errors.New("azurecosmos: native result is missing its numeric score")
		}
		doc, decodeErr := item.document()
		if decodeErr != nil {
			return decodeErr
		}
		return ranking.Add(doc, s.schema.score(*item.Score))
	})
	if queryErr != nil {
		return nil, queryErr
	}
	return ranking.Response()
}

// The projections of the scanning statements: a scanned document, and what
// deleting exactly the version that was scanned requires.
const (
	documentProjection = "c.id, c.content, c.metadata"
	versionProjection  = "c.id, c.metadata, c._etag"
)

// scan charges the raw bytes of every item a projection of the partition returns
// and visits those whose metadata the predicate accepts.
func (s *Store) scan(ctx context.Context, projection string, request vectorstore.ScanRequest, visit func(projectedItem, *document.Document) error) error {
	if err := request.Validate(); err != nil {
		return err
	}
	meter, err := request.Budget.Begin(ctx)
	if err != nil {
		return err
	}
	defer meter.Close()
	ctx = meter.Context()
	err = s.query(ctx, "SELECT "+projection+" FROM c", nil, func(raw []byte) error {
		if chargeErr := meter.Charge(int64(len(raw))); chargeErr != nil {
			return chargeErr
		}
		var item projectedItem
		if decodeErr := jsonv2.Unmarshal(raw, &item); decodeErr != nil {
			return decodeErr
		}
		doc, decodeErr := item.document()
		if decodeErr != nil {
			return decodeErr
		}
		matched, matchErr := filter.Match(request.Filter, doc.Metadata)
		if matchErr != nil || !matched {
			return matchErr
		}
		return visit(item, doc)
	})
	if err != nil {
		return err
	}
	return ctx.Err()
}

// Scan evaluates Core metadata predicates after charging every raw Cosmos item.
// Cosmos continuation pages do not form a multi-page transactional snapshot.
func (s *Store) Scan(ctx context.Context, request vectorstore.ScanRequest) ([]*document.Document, error) {
	var docs []*document.Document
	err := s.scan(ctx, documentProjection, request, func(_ projectedItem, doc *document.Document) error {
		docs = append(docs, doc)
		return vectorstore.ValidateDocument(doc)
	})
	if err != nil {
		return nil, err
	}
	return docs, nil
}

// DeleteMatching verifies the complete authorized scan before the first delete.
// A replacement is protected by its native ETag. Deletes are individually
// acknowledged, not atomic across a partition; failures return a WriteError.
func (s *Store) DeleteMatching(ctx context.Context, predicate filter.Predicate, budget vectorstore.ScanBudget) error {
	if predicate.IsZero() {
		return filter.ErrMissingPredicate
	}
	var ids []string
	var versions []azcore.ETag
	err := s.scan(ctx, versionProjection, vectorstore.ScanRequest{Budget: budget, Filter: predicate}, func(item projectedItem, _ *document.Document) error {
		// An empty If-Match would delete whatever version is current.
		if item.ID == "" || item.ETag == "" {
			return errors.New("azurecosmos: scanned item is missing its ID or ETag")
		}
		ids, versions = append(ids, item.ID), append(versions, item.ETag)
		return nil
	})
	if err != nil {
		return err
	}
	return s.writeItems(ctx, ids, func(i int) error {
		_, err := s.container.DeleteItem(ctx, azcosmos.NewPartitionKeyString(s.partitionKey), ids[i], &azcosmos.ItemOptions{IfMatchEtag: &versions[i]})
		return err
	})
}
