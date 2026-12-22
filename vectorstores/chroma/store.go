package chroma

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"

	v2 "github.com/amikos-tech/chroma-go/pkg/api/v2"
	chromaEmbed "github.com/amikos-tech/chroma-go/pkg/embeddings"
	"github.com/samber/lo"

	"github.com/Tangerg/scope/core/document"
	"github.com/Tangerg/scope/core/vectorstore"
	"github.com/Tangerg/scope/core/vectorstore/filter"
)

// Provider is the stable backend name for host-side attribution.
const Provider = "chroma"

// SpaceMetadataKey identifies the Host-provisioned encoder pairing in the
// physical collection. The native dimension alone cannot establish this identity.
const SpaceMetadataKey = "scope.vector_space"

const (
	metadataField = "scope_metadata"
	pageSize      = 512
)

// Collection supplies native operations and the actual embedding schema. The
// host owns collection creation, index configuration and the SDK's lifecycle.
type Collection interface {
	Schema() *v2.Schema
	Metadata() v2.CollectionMetadata
	Dimension() int
	Upsert(context.Context, ...v2.AddOption) error
	Get(context.Context, ...v2.GetOption) (v2.GetResult, error)
	Query(context.Context, ...v2.QueryOption) (v2.QueryResult, error)
	Delete(context.Context, ...v2.DeleteOption) error
}

type StoreConfig struct {
	Collection Collection
	Space      vectorstore.SpaceID
}

func (s StoreConfig) Validate() error {
	if lo.IsNil(s.Collection) {
		return errors.New("chroma: Collection is required")
	}
	return s.Space.Validate()
}

var (
	_ vectorstore.Upserter  = (*Store)(nil)
	_ vectorstore.Querier   = (*Store)(nil)
	_ vectorstore.IDDeleter = (*Store)(nil)
)

// Store borrows a single collection handle, pinned to a native metric,
// dimension and Host-provisioned encoder space. It owns no encoder or transport.
type Store struct {
	collection Collection
	space      vectorstore.SpaceID
	metric     v2.Space
	dimensions int
}

func NewStore(ctx context.Context, config StoreConfig) (*Store, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if err := config.Validate(); err != nil {
		return nil, err
	}
	metric, dimensions, err := binding(config.Collection, config.Space)
	if err != nil {
		return nil, err
	}
	return &Store{collection: config.Collection, space: config.Space, metric: metric, dimensions: dimensions}, nil
}

func binding(collection Collection, space vectorstore.SpaceID) (v2.Space, int, error) {
	facts := collection.Metadata()
	if lo.IsNil(facts) {
		return "", 0, vectorstore.ErrIncompatibleSpace
	}
	marker, ok := facts.GetString(SpaceMetadataKey)
	if !ok || marker != string(space) {
		return "", 0, fmt.Errorf("chroma: %w: collection must declare %s=%q", vectorstore.ErrIncompatibleSpace, SpaceMetadataKey, space)
	}
	width := collection.Dimension()
	if width <= 0 {
		return "", 0, fmt.Errorf("chroma: %w: the native collection must already have a fixed dimension", vectorstore.ErrIncompatibleSpace)
	}
	schema := collection.Schema()
	if schema == nil {
		return "", 0, fmt.Errorf("chroma: %w: native embedding schema is required", vectorstore.ErrIncompatibleSpace)
	}
	key, ok := schema.GetKey(v2.EmbeddingKey)
	if !ok || key == nil || key.FloatList == nil || key.FloatList.VectorIndex == nil || !key.FloatList.VectorIndex.Enabled || key.FloatList.VectorIndex.Config == nil {
		return "", 0, fmt.Errorf("chroma: %w: native embedding vector index is required", vectorstore.ErrIncompatibleSpace)
	}
	metric := key.FloatList.VectorIndex.Config.Space
	if metric != v2.SpaceCosine && metric != v2.SpaceL2 && metric != v2.SpaceIP {
		return "", 0, fmt.Errorf("chroma: %w: unsupported native distance space %q", vectorstore.ErrIncompatibleSpace, metric)
	}
	return metric, width, nil
}

// storedRecord is one native row with every column a document is restored from.
type storedRecord struct {
	id, text, metadata string
}

func readRecord(id v2.DocumentID, text v2.Document, facts v2.DocumentMetadata) (storedRecord, error) {
	if lo.IsNil(text) || lo.IsNil(facts) {
		return storedRecord{}, fmt.Errorf("chroma: incomplete stored record %q", id)
	}
	encoded, ok := facts.GetString(metadataField)
	if !ok {
		return storedRecord{}, fmt.Errorf("chroma: stored record %q lacks %s", id, metadataField)
	}
	return storedRecord{id: string(id), text: text.ContentString(), metadata: encoded}, nil
}

func (s storedRecord) size() int64 {
	return int64(len(s.id) + len(s.text) + len(s.metadata))
}

func (s storedRecord) document() (*document.Document, error) {
	doc := &document.Document{ID: s.id, Text: s.text}
	if err := doc.UnmarshalStoredMetadata([]byte(s.metadata)); err != nil {
		return nil, fmt.Errorf("chroma: decode Core metadata for %q: %w", s.id, err)
	}
	return doc, nil
}

func (s *Store) Space() vectorstore.SpaceID { return s.space }

// CheckDocument has no native limit to add to the Core document rules.
func (s *Store) CheckDocument(*document.Document) error { return nil }

// Upsert prepares every record before issuing one native RPC. A transport
// failure does not prove that any individual record was rejected.
func (s *Store) Upsert(ctx context.Context, batch *vectorstore.Batch) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if err := batch.ValidateFor(s.space); err != nil {
		return err
	}
	ids := make([]v2.DocumentID, len(batch.Records))
	texts := make([]string, len(ids))
	vectors := make([]chromaEmbed.Embedding, len(ids))
	facts := make([]v2.DocumentMetadata, len(ids))
	for i, record := range batch.Records {
		if err := ctx.Err(); err != nil {
			return err
		}
		raw, err := record.Document.MarshalStoredMetadata()
		if err != nil {
			return err
		}
		narrow, err := vectorstore.Narrow(record.Values, s.dimensions)
		if err != nil {
			return err
		}
		ids[i] = v2.DocumentID(record.Document.ID)
		texts[i] = record.Document.Text
		vectors[i] = chromaEmbed.NewEmbeddingFromFloat32(narrow)
		facts[i] = v2.NewDocumentMetadata(v2.NewStringAttribute(metadataField, string(raw)))
	}
	if err := s.collection.Upsert(ctx, v2.WithIDs(ids...), v2.WithTexts(texts...), v2.WithEmbeddings(vectors...), v2.WithMetadatas(facts...)); err != nil {
		unknown := make([]string, len(ids))
		for i, id := range ids {
			unknown[i] = string(id)
		}
		return vectorstore.NewWriteError(nativeFailure(ctx, "upsert records", err), vectorstore.WriteOutcome{Unconfirmed: unknown})
	}
	return nil
}

func (s *Store) CheckOptions(options vectorstore.SearchOptions) error {
	if err := options.RequireMode(vectorstore.SearchModeSemantic); err != nil {
		return err
	}
	if !options.Filter.IsZero() {
		return vectorstore.ErrUnsupportedFilter
	}
	return nil
}

// distanceScore maps a native distance totally; Core rejects the invalid ones
// it yields. Construction admits only the three spaces, so cosine is the other case.
func distanceScore(space v2.Space, distance float64) vectorstore.Score {
	switch space {
	case v2.SpaceL2:
		return vectorstore.ScoreFromDistance(distance)
	case v2.SpaceIP:
		return vectorstore.ScoreFromOneMinusInnerProductDistance(distance)
	default:
		return vectorstore.ScoreFromCosineDistance(distance)
	}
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
	vector, err := vectorstore.Narrow(request.Values, s.dimensions)
	if err != nil {
		return nil, err
	}
	result, queryErr := s.collection.Query(ctx, v2.WithQueryEmbeddings(chromaEmbed.NewEmbeddingFromFloat32(vector)), v2.WithNResults(request.Options.ResultLimit()), v2.WithInclude(v2.IncludeDocuments, v2.IncludeMetadatas, v2.IncludeDistances))
	if queryErr != nil {
		return nil, nativeFailure(ctx, "query", queryErr)
	}
	ranking := vectorstore.NewRanking(request.Options)
	if err := s.rankResult(ranking, result); err != nil {
		return nil, err
	}
	return ranking.Response()
}

// rankResult reads the single result group of the one query embedding. The
// client passes the server's column arrays through unchecked.
func (s *Store) rankResult(ranking *vectorstore.Ranking, result v2.QueryResult) error {
	idGroups, textGroups, factGroups, distanceGroups := result.GetIDGroups(), result.GetDocumentsGroups(), result.GetMetadatasGroups(), result.GetDistancesGroups()
	if len(idGroups) != 1 || len(textGroups) != 1 || len(factGroups) != 1 || len(distanceGroups) != 1 {
		return errors.New("chroma: query must return one result group")
	}
	ids, texts, facts, distances := idGroups[0], textGroups[0], factGroups[0], distanceGroups[0]
	if len(texts) != len(ids) || len(facts) != len(ids) || len(distances) != len(ids) {
		return errors.New("chroma: query returned ragged columns")
	}
	for i, id := range ids {
		record, err := readRecord(id, texts[i], facts[i])
		if err != nil {
			return err
		}
		doc, err := record.document()
		if err != nil {
			return err
		}
		if err := ranking.Add(doc, distanceScore(s.metric, float64(distances[i]))); err != nil {
			return err
		}
	}
	return nil
}

func (s *Store) DeleteIDs(ctx context.Context, ids []string) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	ids, err := vectorstore.DistinctIDs(ids)
	if err != nil || len(ids) == 0 {
		return err
	}
	nativeIDs := make([]v2.DocumentID, 0, len(ids))
	for _, id := range ids {
		nativeIDs = append(nativeIDs, v2.DocumentID(id))
	}
	if err := s.collection.Delete(ctx, v2.WithIDs(nativeIDs...)); err != nil {
		return nativeFailure(ctx, "delete IDs", err)
	}
	return nil
}

// The SDK's ChromaError keeps transport failures as text, discarding their
// error chain. Cancellation remains owned by the calling context.
func nativeFailure(ctx context.Context, operation string, err error) error {
	return fmt.Errorf("chroma: %s: %w", operation, errors.Join(err, context.Cause(ctx)))
}

// Scan returns the matching documents from observed pages, sorted by ID.
// Counted bytes are ID, document text and stored Core metadata JSON. The SDK has
// already materialized the current page: the byte budget is not a transport
// frame limit. Offset pagination is not a snapshot.
func (s *Store) Scan(ctx context.Context, request vectorstore.ScanRequest) ([]*document.Document, error) {
	if err := request.Validate(); err != nil {
		return nil, err
	}
	meter, err := request.Budget.Begin(ctx)
	if err != nil {
		return nil, err
	}
	defer meter.Close()
	ctx = meter.Context()
	var found []*document.Document
	for offset := 0; ; {
		// One record past the grant proves that the source exceeds it.
		limit := min(pageSize, request.Budget.MaxRecords-offset+1)
		page, err := s.scanPage(ctx, offset, limit)
		if err != nil {
			return nil, err
		}
		if len(page) == 0 {
			break
		}
		if err := meter.ChargePage(len(page), 0); err != nil {
			return nil, err
		}
		for _, record := range page {
			if err := meter.ChargePage(0, record.size()); err != nil {
				return nil, err
			}
			doc, err := record.document()
			if err != nil {
				return nil, err
			}
			if err = vectorstore.ValidateDocument(doc); err != nil {
				return nil, err
			}
			match, err := filter.Match(request.Filter, doc.Metadata)
			if err != nil {
				return nil, fmt.Errorf("chroma: filter document %q: %w", doc.ID, err)
			}
			if match {
				found = append(found, doc)
			}
		}
		offset += len(page)
	}
	slices.SortFunc(found, func(a, b *document.Document) int { return strings.Compare(a.ID, b.ID) })
	if err := ctx.Err(); err != nil {
		return nil, errors.Join(err, context.Cause(ctx))
	}
	return found, nil
}

func (s *Store) scanPage(ctx context.Context, offset, limit int) ([]storedRecord, error) {
	if err := ctx.Err(); err != nil {
		return nil, errors.Join(err, context.Cause(ctx))
	}
	page, err := s.collection.Get(ctx, v2.WithOffset(offset), v2.WithLimit(limit), v2.WithInclude(v2.IncludeDocuments, v2.IncludeMetadatas))
	if err != nil {
		return nil, errors.Join(nativeFailure(ctx, "scan records", err), context.Cause(ctx))
	}
	ids, texts, facts := page.GetIDs(), page.GetDocuments(), page.GetMetadatas()
	if len(texts) != len(ids) || len(facts) != len(ids) {
		return nil, errors.New("chroma: scan returned ragged columns")
	}
	records := make([]storedRecord, len(ids))
	for index, id := range ids {
		if records[index], err = readRecord(id, texts[index], facts[index]); err != nil {
			return nil, err
		}
	}
	return records, nil
}
