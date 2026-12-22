package examples_test

import (
	"context"
	"fmt"
	"strings"

	"github.com/Tangerg/scope/agent/interaction"
	"github.com/Tangerg/scope/agent/toolsearch"
	"github.com/Tangerg/scope/core/embedding"
	"github.com/Tangerg/scope/core/embeddingclient"
	"github.com/Tangerg/scope/rag/vector"
)

func Example_vectorToolSearch() {
	model := embedding.ModelFunc(func(_ context.Context, request *embedding.Request) (*embedding.Response, error) {
		outputs := make([]*embedding.Output, len(request.Texts))
		for i, text := range request.Texts {
			coordinates := []float64{0, 1}
			if strings.Contains(text, "rain") || strings.Contains(text, "forecast") {
				coordinates = []float64{1, 0}
			}
			outputs[i] = &embedding.Output{Embedding: coordinates}
		}
		return embedding.NewResponse(outputs, nil)
	})
	binding := embeddingclient.Config{Model: model}
	encoder := contractValue(vector.NewEncoder(vector.EncoderConfig{Space: "tool-purpose", Documents: binding, Queries: binding}))
	search := contractValue(toolsearch.NewVectorSearcher(toolsearch.VectorSearcherConfig{Encoder: encoder, MinScore: 0.9, Limit: 1}))
	directory := contractValue(interaction.NewToolDirectory([]interaction.ToolCandidate{
		{Name: "conditions", Description: "Read the local forecast."},
		{Name: "reserve", Description: "Book a meeting room."},
	}))
	fmt.Println(contractValue(search.Search(context.Background(), "will it rain?", directory)))
	// Output: [conditions]
}
