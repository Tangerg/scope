package vector_test

import (
	"context"
	"fmt"

	"github.com/Tangerg/scope/core/embedding"
	"github.com/Tangerg/scope/core/embeddingclient"
	"github.com/Tangerg/scope/core/vectorstore"
	"github.com/Tangerg/scope/core/vectorstore/filter"
	"github.com/Tangerg/scope/rag"
	ragvector "github.com/Tangerg/scope/rag/vector"
)

type filterPrinter struct{}

func (filterPrinter) Query(_ context.Context, request *vectorstore.Query) (*vectorstore.SearchResponse, error) {
	fmt.Println(request.Options.Filter)
	return &vectorstore.SearchResponse{}, nil
}

func ExampleRetrieverConfig_filterFunc() {
	tenant := "acme"
	retriever, err := ragvector.NewRetriever(ragvector.RetrieverConfig{
		Encoder: demoEncoder(), VectorStore: filterPrinter{},
		FilterFunc: func(context.Context, rag.Query) (filter.Predicate, error) {
			return filter.EQ("tenant", tenant), nil
		},
	})
	if err != nil {
		panic(err)
	}
	query, err := rag.NewQuery("release notes")
	if err != nil {
		panic(err)
	}
	if _, err := retriever.Retrieve(context.Background(), query); err != nil {
		panic(err)
	}
	// Output: tenant == 'acme'
}

func (filterPrinter) Space() vectorstore.SpaceID { return demoSpace }

func (filterPrinter) CheckOptions(vectorstore.SearchOptions) error { return nil }

const demoSpace vectorstore.SpaceID = "example-v1"

func demoEncoder() *ragvector.Encoder {
	model := embedding.ModelFunc(func(_ context.Context, request *embedding.Request) (*embedding.Response, error) {
		return embedding.NewResponse([]*embedding.Output{{Embedding: []float64{1, 0}}}, nil)
	})
	binding := embeddingclient.Config{Model: model}
	encoder, err := ragvector.NewEncoder(ragvector.EncoderConfig{Space: demoSpace, Documents: binding, Queries: binding})
	if err != nil {
		panic(err)
	}
	return encoder
}
