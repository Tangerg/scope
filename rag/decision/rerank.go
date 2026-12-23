package decision

import (
	"cmp"
	"context"
	"fmt"
	"slices"

	"github.com/samber/lo"

	coredecision "github.com/Tangerg/scope/core/decision"
	"github.com/Tangerg/scope/core/rerank"
)

type RerankModelConfig struct {
	Model coredecision.Model
}

// RerankModel ranks documents by the probability that they are relevant to the
// query.
type RerankModel struct{ model coredecision.Model }

var _ rerank.Model = (*RerankModel)(nil)

func NewRerankModel(config RerankModelConfig) (*RerankModel, error) {
	if lo.IsNil(config.Model) {
		return nil, fmt.Errorf("rag/decision: model is required")
	}
	return &RerankModel{model: config.Model}, nil
}

func (r *RerankModel) Call(ctx context.Context, request *rerank.Request) (*rerank.Response, error) {
	if err := request.Validate(); err != nil {
		return nil, err
	}
	if !request.Options.Extensions.IsZero() {
		return nil, fmt.Errorf("%w: decision reranking cannot project rerank provider options", rerank.ErrInvalidOptions)
	}
	probabilities, err := relevance(ctx, r.model, coredecision.Options{Model: request.Options.Model}, request.Query, request.Documents)
	if err != nil {
		return nil, err
	}
	results := make([]*rerank.Result, len(probabilities))
	for index, probability := range probabilities {
		results[index] = &rerank.Result{Index: index, Score: rerank.Score(probability)}
	}
	slices.SortStableFunc(results, func(left, right *rerank.Result) int { return cmp.Compare(right.Score, left.Score) })
	return rerank.NewResponse(results[:request.Options.ResultLimit(len(results))], nil)
}
