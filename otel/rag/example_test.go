package rag_test

import (
	"context"
	"fmt"

	ragotel "github.com/Tangerg/scope/otel/rag"
	corerag "github.com/Tangerg/scope/rag"
)

func ExampleMiddleware_Retrieve() {
	middleware, err := ragotel.NewMiddleware(ragotel.MiddlewareConfig{})
	if err != nil {
		panic(err)
	}
	retriever := middleware.Retrieve(corerag.RetrieverFunc(
		func(context.Context, corerag.Query) (corerag.Candidates, error) {
			return corerag.Candidates{}, nil
		}))
	query, err := corerag.NewQuery("scope documentation")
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
