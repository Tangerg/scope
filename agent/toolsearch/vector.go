package toolsearch

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"slices"

	"github.com/samber/lo"

	"github.com/Tangerg/scope/agent/interaction"
	"github.com/Tangerg/scope/core/document"
	"github.com/Tangerg/scope/core/vectorstore"
	"github.com/Tangerg/scope/core/vectorstore/inmemory"
)

// VectorEncoder binds both sides of one embedding space. A rag/vector.Encoder
// supplies this contract and meters both catalog and query embeddings.
type VectorEncoder interface {
	Space() vectorstore.SpaceID
	EncodeDocuments(context.Context, []string) ([][]float64, error)
	EncodeQuery(context.Context, string, vectorstore.SearchOptions) (*vectorstore.Query, error)
}

type VectorConfig struct {
	Encoder  VectorEncoder
	Limit    int
	MinScore vectorstore.Score
}

// Vector ranks the current directory by cosine similarity. Its cached index
// contains only names and descriptions from one authorized snapshot.
type Vector struct {
	encoder VectorEncoder
	options vectorstore.SearchOptions
	cache   *directoryIndex[*inmemory.Store]
}

var _ interaction.ToolSearcher = (*Vector)(nil)

func NewVector(config VectorConfig) (*Vector, error) {
	if lo.IsNil(config.Encoder) {
		return nil, errors.New("toolsearch: vector encoder is required")
	}
	if err := config.Encoder.Space().Validate(); err != nil {
		return nil, err
	}
	options := vectorstore.SearchOptions{TopK: cmp.Or(config.Limit, defaultSearchLimit), MinScore: config.MinScore}
	if err := options.Validate(); err != nil {
		return nil, err
	}
	return &Vector{encoder: config.Encoder, options: options, cache: newDirectoryIndex[*inmemory.Store]()}, nil
}

func (v *Vector) Search(ctx context.Context, query string, candidates []interaction.ToolCandidate) ([]string, error) {
	if err := ctx.Err(); err != nil || len(candidates) == 0 {
		return nil, err
	}
	index, err := v.cache.load(ctx, candidates, v.build)
	if err != nil {
		return nil, err
	}
	request, err := v.encoder.EncodeQuery(ctx, query, v.options)
	if err != nil {
		return nil, err
	}
	if request != nil && request.Options != v.options {
		return nil, errors.New("toolsearch: encoder changed the search options")
	}
	result, err := index.Query(ctx, request)
	if err != nil {
		return nil, err
	}
	names := make([]string, len(result.Results))
	for i, hit := range result.Results {
		names[i] = hit.Document.ID
	}
	return names, nil
}

func (v *Vector) build(ctx context.Context, candidates []interaction.ToolCandidate) (*inmemory.Store, error) {
	docs := make([]*document.Document, len(candidates))
	for i, candidate := range candidates {
		docs[i] = &document.Document{ID: candidate.Name, Text: candidate.Name + "\n" + candidate.Description}
	}
	if err := vectorstore.ValidateDocuments(docs); err != nil {
		return nil, err
	}
	var index *inmemory.Store
	const batchSize = 32
	for group := range slices.Chunk(docs, batchSize) {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		texts := make([]string, len(group))
		for i, doc := range group {
			texts[i] = doc.Text
		}
		coordinates, err := v.encoder.EncodeDocuments(ctx, texts)
		if err != nil {
			return nil, err
		}
		if len(coordinates) != len(group) {
			return nil, fmt.Errorf("toolsearch: got %d embeddings for %d tools", len(coordinates), len(group))
		}
		if index == nil {
			index, err = inmemory.NewStore(ctx, inmemory.StoreConfig{Space: v.encoder.Space(), Dimensions: len(coordinates[0])})
			if err != nil {
				return nil, err
			}
		}
		batch := &vectorstore.Batch{Space: v.encoder.Space(), Records: make([]vectorstore.Record, len(group))}
		for i, doc := range group {
			batch.Records[i] = vectorstore.Record{Document: doc, Values: coordinates[i]}
		}
		if err := index.Upsert(ctx, batch); err != nil {
			return nil, err
		}
	}
	return index, nil
}

// ClearIndex detaches the current directory immediately. In-flight callers
// can finish with their own snapshot without repopulating the cleared index.
func (v *Vector) ClearIndex() {
	v.cache.clear()
}
