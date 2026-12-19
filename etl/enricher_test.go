package etl_test

import (
	"context"
	"fmt"
	"testing"

	"github.com/Tangerg/scope/core/chat"
	"github.com/Tangerg/scope/core/document"
	"github.com/Tangerg/scope/etl"
)

func ExampleEnricher() {
	doc := &document.Document{ID: "returns", Text: "Unopened purchases can be returned in 30 days."}
	doc.Provenance = document.NewProvenance("manual/returns", []byte(doc.Text))
	model := chat.ModelFunc(func(_ context.Context, request *chat.Request) (*chat.Response, error) {
		if request.Options.OutputFormat == nil || request.Messages[1].Text() != doc.Text {
			return nil, fmt.Errorf("fixture requires the original text and typed format")
		}
		return &chat.Response{Output: &chat.Output{
			Message:      new(chat.NewAssistantMessage(chat.NewTextPart(`{"keywords":["returns","deadline"],"summary":"30 days for unopened purchases"}`))),
			FinishReason: chat.FinishReasonStop,
		}}, nil
	})
	enricher, err := etl.NewEnricher(etl.EnricherConfig{Model: model, Options: chat.Options{Model: "fixture"}, PolicyRevision: "returns-v1", MaxSourceBytes: 512})
	if err != nil {
		panic(err)
	}
	generated, err := enricher.Enrich(context.Background(), doc)
	if err != nil {
		panic(err)
	}
	facts, found, err := generated.Metadata.Decode[etl.Enrichment](etl.EnrichmentKey)
	if err != nil || !found {
		panic("missing generated metadata")
	}
	fmt.Println(generated.Text)
	fmt.Println(facts.Keywords, facts.SourceRevision == doc.Provenance.Revision)
	// Output:
	// Unopened purchases can be returned in 30 days.
	// [returns deadline] true
}

func TestEnrichmentFailureRetainsTheOriginalSource(t *testing.T) {
	source := &document.Document{ID: "source", Text: "Original text"}
	source.Provenance = document.NewProvenance("docs/source", []byte(source.Text))
	for _, body := range []string{`{"summary":"","keywords":[]}`, `{"summary":"Valid","keywords":["duplicate","DUPLICATE"]}`, `{"summary":"missing keywords"}`} {
		model := chat.ModelFunc(func(context.Context, *chat.Request) (*chat.Response, error) {
			return chat.NewResponse(&chat.Output{Message: new(chat.NewAssistantMessage(chat.NewTextPart(body))), FinishReason: chat.FinishReasonStop}, nil)
		})
		enricher, err := etl.NewEnricher(etl.EnricherConfig{Model: model, Options: chat.Options{Model: "fixture"}, PolicyRevision: "revision", MaxSourceBytes: 256})
		if err != nil {
			t.Fatal(err)
		}
		result, err := enricher.Enrich(t.Context(), source)
		if err == nil || result != nil || !source.Metadata.IsZero() || source.Text != "Original text" {
			t.Fatalf("invalid generated data mutated the source: %+v, %v", result, err)
		}
	}
}
