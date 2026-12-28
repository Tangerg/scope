// Package vector retrieves documents from a vector store.
package vector

import (
	"context"
	"errors"
	"fmt"

	"github.com/samber/lo"

	"github.com/Tangerg/scope/core/vectorstore"
	"github.com/Tangerg/scope/core/vectorstore/filter"
	"github.com/Tangerg/scope/rag"
)

// Source is a vector store for a [Retriever].
type Source interface {
	vectorstore.Querier
	Space() vectorstore.SpaceID
	// CheckOptions returns an error if the store does not support the options.
	// The [Retriever] calls it before it encodes a query, with options that
	// [vectorstore.SearchOptions.Validate] accepts.
	CheckOptions(vectorstore.SearchOptions) error
}

type RetrieverConfig struct {
	Encoder     *Encoder
	VectorStore Source

	// TopK, MinScore, and SearchMode are those of [vectorstore.SearchOptions].
	TopK int

	MinScore vectorstore.Score

	SearchMode vectorstore.SearchMode

	// FilterFunc, if set, returns the metadata filter for a query. No other
	// filter applies, so FilterFunc must add restrictions such as the tenant.
	FilterFunc func(ctx context.Context, query rag.Query) (filter.Predicate, error)
}

var _ rag.Retriever = (*Retriever)(nil)

type Retriever struct {
	encoder     *Encoder
	vectorStore Source
	options     vectorstore.SearchOptions
	filterFunc  func(ctx context.Context, query rag.Query) (filter.Predicate, error)
}

func NewRetriever(config RetrieverConfig) (*Retriever, error) {
	if lo.IsNil(config.VectorStore) || config.Encoder == nil {
		return nil, errors.New("rag/vector: query source and encoder are required")
	}
	options := vectorstore.SearchOptions{TopK: config.TopK, MinScore: config.MinScore, Mode: config.SearchMode}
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
