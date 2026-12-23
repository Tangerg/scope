package rag

import (
	"cmp"
	"context"
	jsonv2 "encoding/json/v2"
	"errors"
	"fmt"
	"math"
	"slices"

	"github.com/Tangerg/scope/core/document"
)

var (
	// ErrInvalidCandidate reports a candidate with an invalid document or a
	// score that is not finite.
	ErrInvalidCandidate = errors.New("rag: invalid retrieval candidate")
	// ErrInvalidReranking reports candidates that a rerank model cannot
	// receive, or an invalid ranking from it.
	ErrInvalidReranking = errors.New("rag: invalid reranking")
	ErrNilTransformer   = errors.New("rag: transformer must not be nil")
	ErrNilExpander      = errors.New("rag: expander must not be nil")
	ErrNilRefiner       = errors.New("rag: refiner must not be nil")
	ErrEmptyExpansion   = errors.New("rag: expander returned no queries")
	// ErrInvalidExpansion reports invalid, missing, or duplicate queries of an
	// [Expander].
	ErrInvalidExpansion = errors.New("rag: invalid query expansion")
)

// Candidate is a retrieved document with its score.
type Candidate struct {
	Document *document.Document `json:"document"`
	Score    Score              `json:"score"`
}

// Score orders the candidates of one result and must be finite. Scores of
// different results are not comparable.
type Score float64

func (s Score) Float64() float64 { return float64(s) }

func (s Score) Validate() error {
	if math.IsNaN(float64(s)) || math.IsInf(float64(s), 0) {
		return fmt.Errorf("%w: score must be finite", ErrInvalidCandidate)
	}
	return nil
}

// Clone returns a deep copy.
func (c Candidate) Clone() Candidate {
	c.Document = c.Document.Clone()
	return c
}

// Candidates holds the candidates of one result, usually in order of relevance.
type Candidates []Candidate

func (c Candidates) Clone() Candidates {
	if c == nil {
		return nil
	}
	clone := make(Candidates, len(c))
	for index, candidate := range c {
		clone[index] = candidate.Clone()
	}
	return clone
}

func (c Candidates) Validate() error {
	for index, candidate := range c {
		if err := candidate.Validate(); err != nil {
			return fmt.Errorf("rag: candidate %d: %w", index, err)
		}
	}
	return nil
}

type documentKey struct{ id, origin string }

func (c Candidate) documentKey() (documentKey, error) {
	k := documentKey{id: c.Document.ID}
	if k.id == "" || c.Document.Provenance == nil {
		return k, nil
	}
	origin, err := jsonv2.Marshal(c.Document.Provenance)
	if err != nil {
		return documentKey{}, fmt.Errorf("%w: encode provenance: %w", ErrInvalidCandidate, err)
	}
	k.origin = string(origin)
	return k, nil
}

func (c Candidates) sortByScore() {
	slices.SortStableFunc(c, func(left, right Candidate) int {
		return cmp.Compare(right.Score, left.Score)
	})
}

func (c Candidate) Validate() error {
	if c.Document == nil {
		return fmt.Errorf("%w: document must not be nil", ErrInvalidCandidate)
	}
	if err := c.Document.Validate(); err != nil {
		return fmt.Errorf("%w: document: %w", ErrInvalidCandidate, err)
	}
	if err := c.Score.Validate(); err != nil {
		return err
	}
	return nil
}

type Transformer interface {
	// Transform rewrites query without changing what it asks for.
	Transform(ctx context.Context, query Query) (Query, error)
}

type TransformerFunc func(context.Context, Query) (Query, error)

func (t TransformerFunc) Transform(ctx context.Context, query Query) (Query, error) {
	return t(ctx, query)
}

type Expander interface {
	// Expand returns variants or parts of query, at least one and no two with
	// the same text. Their order decides between candidates with equal scores.
	Expand(ctx context.Context, query Query) ([]Query, error)
}

type ExpanderFunc func(context.Context, Query) ([]Query, error)

func (e ExpanderFunc) Expand(ctx context.Context, query Query) ([]Query, error) {
	return e(ctx, query)
}

type Retriever interface {
	// Retrieve returns valid candidates in order of relevance.
	Retrieve(ctx context.Context, query Query) (Candidates, error)
}

type RetrieverFunc func(context.Context, Query) (Candidates, error)

func (r RetrieverFunc) Retrieve(ctx context.Context, query Query) (Candidates, error) {
	return r(ctx, query)
}

type Refiner interface {
	// Refine returns some or all of candidates in its own order. An empty
	// result means that none of them is relevant.
	Refine(ctx context.Context, query Query, candidates Candidates) (Candidates, error)
}

type RefinerFunc func(context.Context, Query, Candidates) (Candidates, error)

func (r RefinerFunc) Refine(ctx context.Context, query Query, candidates Candidates) (Candidates, error) {
	return r(ctx, query, candidates)
}
