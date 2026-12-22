// Package vector adapts core vector search to the rag Retriever contract.
// Search policy is fixed at construction, and [RetrieverConfig.FilterFunc] is
// the only source of a retrieval's metadata filter.
package vector

import (
	"context"
	"errors"
	"fmt"

	"github.com/samber/lo"

	corevs "github.com/Tangerg/scope/core/vectorstore"
	"github.com/Tangerg/scope/core/vectorstore/filter"
	"github.com/Tangerg/scope/rag"
)

// Source names its vector space and its native search limits, so a search it
// cannot answer fails before the query is encoded.
type Source interface {
	corevs.Querier
	Space() corevs.SpaceID
	// CheckOptions receives options that already satisfy
	// [corevs.SearchOptions.Validate].
	CheckOptions(corevs.SearchOptions) error
}

type RetrieverConfig struct {
	Encoder     *Encoder
	VectorStore Source

	// TopK caps the number of returned documents. Zero uses
	// [corevs.DefaultTopK]; negative values are invalid.
	TopK int

	// MinScore filters semantic matches below this relevance threshold. Hybrid
	// mode requires zero because fusion scores are not portable across stores.
	// Range [0.0, 1.0].
	MinScore corevs.Score

	// SearchMode selects semantic or native hybrid retrieval. The zero value is
	// semantic; a store that cannot honor hybrid returns a typed error.
	SearchMode corevs.SearchMode

	// FilterFunc builds each retrieval's metadata filter from the query and is
	// the filter's only source. Host policy such as tenant isolation is bound
	// into it when the Retriever is built. Nil applies no filter; an error
	// fails the retrieval before the store is searched.
	FilterFunc func(ctx context.Context, query rag.Query) (filter.Predicate, error)
}

var _ rag.Retriever = (*Retriever)(nil)

type Retriever struct {
	encoder     *Encoder
	vectorStore Source
	options     corevs.SearchOptions
	filterFunc  func(ctx context.Context, query rag.Query) (filter.Predicate, error)
}

func NewRetriever(config RetrieverConfig) (*Retriever, error) {
	if lo.IsNil(config.VectorStore) || config.Encoder == nil {
		return nil, errors.New("rag/vector: query source and encoder are required")
	}
	options := corevs.SearchOptions{TopK: config.TopK, MinScore: config.MinScore, Mode: config.SearchMode}
	if err := options.Validate(); err != nil {
		return nil, fmt.Errorf("rag: vector-store search options: %w", err)
	}
	if err := config.VectorStore.CheckOptions(options); err != nil {
		return nil, err
	}
	if err := config.Encoder.Space().Require(config.VectorStore.Space()); err != nil {
		return nil, err
	}
	return &Retriever{vectorStore: config.VectorStore, encoder: config.Encoder, options: options, filterFunc: config.FilterFunc}, nil
}

func (r *Retriever) Retrieve(ctx context.Context, query rag.Query) (rag.Candidates, error) {
	if ctxErr := ctx.Err(); ctxErr != nil {
		return nil, ctxErr
	}
	if err := query.Validate(); err != nil {
		return nil, err
	}

	options := r.options
	if r.filterFunc != nil {
		expr, err := r.filterFunc(ctx, query)
		if err != nil {
			return nil, fmt.Errorf("rag: build vector-store filter: %w", err)
		}
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		options.Filter = expr
		if err := options.Validate(); err != nil {
			return nil, err
		}
		if err := r.vectorStore.CheckOptions(options); err != nil {
			return nil, err
		}
	}
	request, err := r.encoder.EncodeQuery(ctx, query.Text(), options)
	if err != nil {
		return nil, err
	}
	response, err := r.vectorStore.Query(ctx, request)
	if err != nil {
		return nil, err
	}
	if ctxErr := ctx.Err(); ctxErr != nil {
		return nil, ctxErr
	}
	if err := response.ValidateFor(options); err != nil {
		return nil, fmt.Errorf("rag: vector-store response: %w", err)
	}
	candidates := make(rag.Candidates, 0, len(response.Results))
	for _, result := range response.Results {
		candidates = append(candidates, rag.Candidate{Document: result.Document.Clone(), Score: rag.Score(result.Score.Float64())})
	}
	return candidates, nil
}
