package embedding_test

import (
	"context"
	"fmt"

	"github.com/Tangerg/scope/core/embedding"
	otelembedding "github.com/Tangerg/scope/otel/embedding"
)

func ExampleMiddleware_Call() {
	middleware, err := otelembedding.NewMiddleware(otelembedding.MiddlewareConfig{Provider: "example"})
	if err != nil {
		panic(err)
	}
	model := middleware.Call(embedding.ModelFunc(func(context.Context, *embedding.Request) (*embedding.Response, error) {
		return &embedding.Response{Metadata: &embedding.ResponseMetadata{Model: "served-model"}}, nil
	}))
	request, err := embedding.NewRequest([]string{"text"})
	if err != nil {
		panic(err)
	}
	response, err := model.Call(context.Background(), request)
	if err != nil {
		panic(err)
	}

	fmt.Println(response.Metadata.Model)
	// Output:
	// served-model
}
