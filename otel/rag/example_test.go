package rag_test

import (
	"context"
	"fmt"

	otelrag "github.com/Tangerg/scope/otel/rag"
	"github.com/Tangerg/scope/rag"
)

func ExampleMiddleware_Retrieve() {
	middleware, err := otelrag.NewMiddleware(otelrag.MiddlewareConfig{})
	if err != nil {
		panic(err)
	}
	retriever := middleware.Retrieve(rag.RetrieverFunc(
		func(context.Context, rag.Query) (rag.Candidates, error) {
			return rag.Candidates{}, nil
		}))
	query, err := rag.NewQuery("scope documentation")
	if err != nil {
		panic(err)
	}
	candidates, err := retriever.Retrieve(context.Background(), query)
	if err != nil {
		panic(err)
	}
	fmt.Println(len(candidates))
	// Output:
	// 0
}
