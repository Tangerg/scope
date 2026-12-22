package toolsearch

import (
	"cmp"
	"context"
	"errors"
	"fmt"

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

type VectorSearcherConfig struct {
	Encoder  VectorEncoder
	Limit    int
	MinScore vectorstore.Score
}

// VectorSearcher ranks the current directory by cosine similarity. Its cached index
// contains only names and descriptions from one authorized snapshot.
type VectorSearcher struct {
	encoder VectorEncoder
	options vectorstore.SearchOptions
	cache   *directoryIndex[*inmemory.Store]
}

var _ interaction.ToolSearcher = (*VectorSearcher)(nil)

func NewVectorSearcher(config VectorSearcherConfig) (*VectorSearcher, error) {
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
	return &VectorSearcher{encoder: config.Encoder, options: options, cache: newDirectoryIndex[*inmemory.Store]()}, nil
}

func (v *VectorSearcher) Search(ctx context.Context, query string, directory interaction.ToolDirectory) ([]string, error) {
	if err := ctx.Err(); err != nil || directory.Len() == 0 {
		return nil, err
	}
	index, err := v.cache.load(ctx, directory, v.build)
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

func (v *VectorSearcher) build(ctx context.Context, directory interaction.ToolDirectory) (*inmemory.Store, error) {
	var index *inmemory.Store
	const batchSize = 32
	for start := 0; start < directory.Len(); start += batchSize {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		width := min(batchSize, directory.Len()-start)
		texts := make([]string, width)
		docs := make([]document.Document, width)
		for i := range width {
			candidate := directory.At(start + i)
			text := candidate.Name + "\n" + candidate.Description
			texts[i] = text
			docs[i] = document.Document{ID: candidate.Name, Text: text}
		}
		coordinates, err := v.encoder.EncodeDocuments(ctx, texts)
		if err != nil {
			return nil, err
		}
		if len(coordinates) != width {
			return nil, fmt.Errorf("toolsearch: got %d embeddings for %d tools", len(coordinates), width)
		}
		if index == nil {
			index, err = inmemory.NewStore(ctx, inmemory.StoreConfig{Space: v.encoder.Space(), Dimensions: len(coordinates[0])})
			if err != nil {
				return nil, err
			}
		}
		batch := &vectorstore.Batch{Space: v.encoder.Space(), Records: make([]vectorstore.Record, width)}
		for i := range docs {
			batch.Records[i] = vectorstore.Record{Document: &docs[i], Values: coordinates[i]}
		}
		if err := index.Upsert(ctx, batch); err != nil {
			return nil, err
		}
	}
	return index, nil
}

// ClearIndex detaches the current directory immediately. In-flight callers
// can finish with their own snapshot without repopulating the cleared index.
func (v *VectorSearcher) ClearIndex() {
	v.cache.clear()
}
