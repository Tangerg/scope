package rag_test

import (
	"context"
	"fmt"
	"strings"

	"github.com/Tangerg/scope/core/document"
	"github.com/Tangerg/scope/rag"
)

func corpus(texts ...string) rag.RetrieverFunc {
	return func(_ context.Context, query rag.Query) (rag.Candidates, error) {
		var candidates rag.Candidates
		for _, text := range texts {
			if !strings.Contains(text, query.Text()) {
				continue
			}
			found, err := document.NewDocument(text, nil)
			if err != nil {
				return nil, err
			}
			candidates = append(candidates, rag.Candidate{Document: found, Score: 1})
		}
		return candidates, nil
	}
}

// Example composes stages around one retriever and routes queries by
// implementing Retriever.
func Example() {
	logs := corpus("error: disk full", "error: timeout")
	docs := corpus("disk layout guide")
	routed := rag.RetrieverFunc(func(ctx context.Context, query rag.Query) (rag.Candidates, error) {
		if strings.HasPrefix(query.Text(), "error") {
			return logs(ctx, query)
		}
		return docs(ctx, query)
	})

	lowercase := rag.TransformerFunc(func(_ context.Context, query rag.Query) (rag.Query, error) {
		return rag.NewQuery(strings.ToLower(query.Text()))
	})
	retriever, err := rag.Transform(routed, lowercase)
	if err != nil {
		panic(err)
	}
	top, err := rag.TopK(1)
	if err != nil {
		panic(err)
	}
	retriever, err = rag.Refine(retriever, top)
	if err != nil {
		panic(err)
	}

	query, err := rag.NewQuery("ERROR")
	if err != nil {
		panic(err)
	}
	candidates, err := retriever.Retrieve(context.Background(), query)
	if err != nil {
		panic(err)
	}
	for _, candidate := range candidates {
		fmt.Println(candidate.Document.Text)
	}
	// Output: error: disk full
}
