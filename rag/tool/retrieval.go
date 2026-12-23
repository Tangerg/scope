// Package tool offers a retriever to a model as a tool.
package tool

import (
	"context"
	"fmt"

	"github.com/samber/lo"

	coretool "github.com/Tangerg/scope/core/tool"
	"github.com/Tangerg/scope/rag"
)

type RetrievalConfig struct {
	Name        string
	Description string
	Retriever   rag.Retriever
}

type RetrievalRequest struct {
	Query string `json:"query" jsonschema:"minLength=1" jsonschema_description:"Natural-language query to retrieve evidence for."`
}

type RetrievalOutput struct {
	Candidates rag.Candidates `json:"candidates"`
}

// NewRetrieval returns a tool that takes a query and returns the retrieved
// candidates.
func NewRetrieval(config RetrievalConfig) (coretool.Func[RetrievalRequest, RetrievalOutput], error) {
	if lo.IsNil(config.Retriever) {
		return coretool.Func[RetrievalRequest, RetrievalOutput]{}, rag.ErrNilRetriever
	}
	return coretool.NewFunc(
		coretool.FuncConfig{Name: config.Name, Description: config.Description, Effect: coretool.EffectSafe},
		func(ctx context.Context, input RetrievalRequest) (RetrievalOutput, error) {
			query, err := rag.NewQuery(input.Query)
			if err != nil {
				return RetrievalOutput{}, inputFailure(fmt.Errorf("rag: retrieval tool query: %w", err))
			}
			if ctxErr := ctx.Err(); ctxErr != nil {
				return RetrievalOutput{}, ctxErr
			}
			candidates, err := config.Retriever.Retrieve(ctx, query)
			if err != nil {
				return RetrievalOutput{}, err
			}
			if candidateErr := candidates.Validate(); candidateErr != nil {
				return RetrievalOutput{}, candidateErr
			}
			if ctxErr := ctx.Err(); ctxErr != nil {
				return RetrievalOutput{}, ctxErr
			}
			return RetrievalOutput{Candidates: candidates}, nil
		},
	)
}

func inputFailure(cause error) error {
	return coretool.FailureFromCause(coretool.FailureKindFailed, cause)
}
