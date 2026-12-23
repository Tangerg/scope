package rag

import (
	"context"
	"errors"
	"fmt"
	"slices"

	"github.com/samber/lo"
)

var ErrInvalidRankConstant = errors.New("rag: reciprocal-rank constant must not be negative")

const DefaultReciprocalRankConstant = 60

// ReciprocalRankFusionConfig configures reciprocal rank fusion, in which a
// candidate at rank r of a result, counted from one, scores 1/(RankConstant+r).
// Zero selects [DefaultReciprocalRankConstant].
type ReciprocalRankFusionConfig struct {
	RankConstant int
}

func (r ReciprocalRankFusionConfig) normalize() (ReciprocalRankFusionConfig, error) {
	if r.RankConstant < 0 {
		return ReciprocalRankFusionConfig{}, ErrInvalidRankConstant
	}
	if r.RankConstant == 0 {
		r.RankConstant = DefaultReciprocalRankConstant
	}
	return r, nil
}

type FusionConfig struct {
	Retrievers []Retriever
	Fusion     ReciprocalRankFusionConfig
	// MaxConcurrentRetrievals limits the retrievals that run at once for one
	// query. Zero selects [DefaultMaxConcurrentRetrievals].
	MaxConcurrentRetrievals int
}

// Fuse returns a [Retriever] that sends the query to several retrievers and
// combines their results by reciprocal rank fusion, which ignores the scores in
// them. It merges the candidates that a [Deduplicator] regards as the same
// document. If a retrieval fails, Fuse cancels the others and returns the
// error.
func Fuse(config FusionConfig) (*PipelineRetriever, error) {
	fusion, err := config.Fusion.normalize()
	if err != nil {
		return nil, err
	}
	concurrency, err := normalizeRetrievalConcurrency(config.MaxConcurrentRetrievals)
	if err != nil {
		return nil, err
	}
	if len(config.Retrievers) == 0 {
		return nil, fmt.Errorf("rag: fusion requires at least one retriever: %w", ErrNilRetriever)
	}
	retrievers := slices.Clone(config.Retrievers)
	for index, retriever := range retrievers {
		if lo.IsNil(retriever) {
			return nil, fmt.Errorf("rag: fusion retriever %d: %w", index, ErrNilRetriever)
		}
	}
	return &PipelineRetriever{run: func(ctx context.Context, query Query) (Candidates, error) {
		rankings, err := parallelResults(ctx, "rag: fuse", retrievers, "retriever", concurrency,
			func(ctx context.Context, retriever Retriever) (Candidates, error) {
				return retrieve(ctx, query, retriever.Retrieve)
			})
		if err != nil {
			return nil, err
		}
		return fuseRankings(ctx, rankings, fusion.RankConstant)
	}}, nil
}

func fuseRankings(ctx context.Context, rankings []Candidates, rankConstant int) (Candidates, error) {
	type position struct {
		candidate   int
		lastRanking int
	}
	positions := make(map[documentKey]position)
	var fused Candidates

	for source, ranking := range rankings {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		for index, candidate := range ranking {
			identity, err := candidate.documentKey()
			if err != nil {
				return nil, err
			}
			contribution := Score(1 / (float64(rankConstant) + float64(index) + 1))
			if previous, found := positions[identity]; found {
				if previous.lastRanking != source {
					fused[previous.candidate].Score += contribution
					previous.lastRanking = source
					positions[identity] = previous
				}
				continue
			}
			if identity.id != "" {
				positions[identity] = position{candidate: len(fused), lastRanking: source}
			}
			candidate.Score = contribution
			fused = append(fused, candidate)
		}
	}

	fused.sortByScore()
	return fused, nil
}
