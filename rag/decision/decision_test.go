package decision_test

import (
	"context"
	"errors"
	"strings"
	"testing"

	coredecision "github.com/Tangerg/scope/core/decision"
	"github.com/Tangerg/scope/core/document"
	"github.com/Tangerg/scope/core/rerank"
	"github.com/Tangerg/scope/rag"
	decisionrag "github.com/Tangerg/scope/rag/decision"
)

func TestDecisionRefinementPreservesEvidenceAndUsesQuestionOrder(t *testing.T) {
	model := coredecision.ModelFunc(func(_ context.Context, request *coredecision.Request) (*coredecision.Response, error) {
		if len(request.Questions) != 2 || !strings.Contains(string(request.Input), "refund") {
			t.Fatalf("missing relevance evidence: %+v", request)
		}
		return &coredecision.Response{Answers: []coredecision.Answer{
			{Name: "document_0", Predicate: new(coredecision.Probability(0.2))},
			{Name: "document_1", Predicate: new(coredecision.Probability(0.8))},
		}}, nil
	})
	query, err := rag.NewQuery("Can I get a refund?")
	if err != nil {
		t.Fatal(err)
	}
	evidence := &document.Document{ID: "return-policy", Text: "Request a refund within 30 days.", Provenance: document.NewProvenance("policy", []byte("return-policy"))}
	candidates := rag.Candidates{{Document: &document.Document{Text: "Company hours"}, Score: 0.9}, {Document: evidence, Score: 0.1}}
	filter, err := decisionrag.NewFilter(decisionrag.FilterConfig{Model: model, Threshold: 0.7})
	if err != nil {
		t.Fatal(err)
	}
	filtered, err := filter.Refine(t.Context(), query, candidates)
	if err != nil || len(filtered) != 1 || filtered[0].Document == evidence || filtered[0].Document.ID != evidence.ID || filtered[0].Document.Provenance.Revision != evidence.Provenance.Revision || filtered[0].Score != 0.1 {
		t.Fatalf("filtered evidence: %+v, %v", filtered, err)
	}
	ranker, err := decisionrag.NewRerankModel(decisionrag.RerankModelConfig{Model: model})
	if err != nil {
		t.Fatal(err)
	}
	ranking := &rerank.Request{Query: query.Text(), Documents: []string{"Company hours", evidence.Text}, Options: rerank.Options{TopK: new(1)}}
	response, err := ranker.Call(t.Context(), ranking)
	if err != nil || len(response.Results) != 1 || response.Results[0].Index != 1 || response.Results[0].Score != 0.8 {
		t.Fatalf("decision ranking: %+v, %v", response, err)
	}
}

func TestDecisionRefinementFailsBeforeCallingProviderOnInvalidEvidence(t *testing.T) {
	encodeFailure := errors.New("evidence is inaccessible")
	model := coredecision.ModelFunc(func(_ context.Context, _ *coredecision.Request) (*coredecision.Response, error) {
		t.Fatal("invalid evidence reached the model")
		return nil, nil
	})
	if _, configErr := decisionrag.NewFilter(decisionrag.FilterConfig{Model: model, Threshold: 1.1}); configErr == nil {
		t.Fatal("invalid probability was accepted")
	}
	filter, err := decisionrag.NewFilter(decisionrag.FilterConfig{
		Model: model, Formatter: document.FormatterFunc(func(*document.Document) (string, error) { return "", encodeFailure }),
	})
	if err != nil {
		t.Fatal(err)
	}
	query, err := rag.NewQuery("refund")
	if err != nil {
		t.Fatal(err)
	}
	candidates := rag.Candidates{{Document: &document.Document{Text: "Return policy"}}}
	if _, refineErr := filter.Refine(t.Context(), rag.Query{}, candidates); refineErr == nil {
		t.Fatal("invalid query was accepted")
	}
	if _, refineErr := filter.Refine(t.Context(), query, candidates); !errors.Is(refineErr, encodeFailure) {
		t.Fatalf("formatter error was lost: %v", refineErr)
	}
	canceled, cancel := context.WithCancel(t.Context())
	cancel()
	if _, refineErr := filter.Refine(canceled, query, candidates); !errors.Is(refineErr, context.Canceled) {
		t.Fatalf("canceled call was attempted: %v", refineErr)
	}
	if _, configErr := decisionrag.NewRerankModel(decisionrag.RerankModelConfig{}); configErr == nil {
		t.Fatal("missing model was accepted")
	}
	ranker, err := decisionrag.NewRerankModel(decisionrag.RerankModelConfig{Model: model})
	if err != nil {
		t.Fatal(err)
	}
	if _, callErr := ranker.Call(t.Context(), &rerank.Request{}); callErr == nil {
		t.Fatal("invalid rerank request was accepted")
	}
}

func TestDecisionFilterReportsRefusal(t *testing.T) {
	model := coredecision.ModelFunc(func(_ context.Context, _ *coredecision.Request) (*coredecision.Response, error) {
		return &coredecision.Response{Answers: []coredecision.Answer{{Name: "document_0", Refusal: &coredecision.Refusal{}}}}, nil
	})
	filter, err := decisionrag.NewFilter(decisionrag.FilterConfig{Model: model})
	if err != nil {
		t.Fatal(err)
	}
	query, err := rag.NewQuery("test")
	if err != nil {
		t.Fatal(err)
	}
	if got, err := filter.Refine(t.Context(), query, rag.Candidates{{Document: &document.Document{Text: "example"}}}); got != nil || err == nil {
		t.Fatalf("refused relevance was admitted: %+v, %v", got, err)
	}
}
