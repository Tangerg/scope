package toolsearch_test

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"

	"github.com/Tangerg/scope/agent/interaction"
	"github.com/Tangerg/scope/agent/toolsearch"
	"github.com/Tangerg/scope/core/decision"
)

type shortlistFunc func(context.Context, string, interaction.ToolDirectory) ([]string, error)

func (s shortlistFunc) Search(ctx context.Context, query string, candidates interaction.ToolDirectory) ([]string, error) {
	return s(ctx, query, candidates)
}

func TestDecisionSearchOnlyEvaluatesShortlistedTools(t *testing.T) {
	candidates := exampleValue(interaction.NewToolDirectory([]interaction.ToolCandidate{{Name: "lookup", Description: "Lookup orders"}, {Name: "archive", Description: "Archive orders"}, {Name: "quote", Description: "Quote a poem"}}))
	var calls int
	model := decision.ModelFunc(func(_ context.Context, request decision.Request) (*decision.Response, error) {
		calls++
		if request.QuestionCount() != 2 || strings.Contains(string(request.Input()), "poem") {
			t.Fatalf("wrong decision scope: %+v", request)
		}
		return &decision.Response{Answers: []decision.Answer{
			{Name: "archive", Predicate: new(decision.Probability(0.1))},
			{Name: "lookup", Predicate: new(decision.Probability(0.9))},
		}}, nil
	})
	search := exampleValue(toolsearch.NewDecision(toolsearch.DecisionConfig{Model: model, Threshold: 0.7}))
	got, err := search.Search(t.Context(), "Orders", candidates)
	if err != nil || !slices.Equal(got, []string{"lookup"}) || calls != 1 {
		t.Fatalf("search: %v, %v, calls=%d", got, err, calls)
	}
	got, err = search.Search(t.Context(), "absent", candidates)
	if err != nil || len(got) != 0 || calls != 1 {
		t.Fatalf("empty shortlist: %v, %v, calls=%d", got, err, calls)
	}
}

func TestDecisionCorrelatesAnswersWithTheSubmittedShortlist(t *testing.T) {
	directory := exampleValue(interaction.NewToolDirectory([]interaction.ToolCandidate{{Name: "weather"}}))
	model := decision.ModelFunc(func(_ context.Context, request decision.Request) (*decision.Response, error) {
		question := request.Question(0)
		question.Name = "other"
		request = exampleValue(decision.NewRequest(request.Input(), []decision.Question{question}))
		return decision.NewResponse([]decision.Answer{{Name: request.Question(0).Name, Predicate: new(decision.Probability(1))}}, nil)
	})
	search := exampleValue(toolsearch.NewDecision(toolsearch.DecisionConfig{Model: model}))
	hits, err := search.Search(t.Context(), "weather", directory)
	if !errors.Is(err, decision.ErrInvalidResponse) || len(hits) != 0 {
		t.Fatalf("substituted answer returned %v, %v", hits, err)
	}
}

func TestDecisionSearchReportsInvalidHitsAndUnavailableJudgment(t *testing.T) {
	candidates := exampleValue(interaction.NewToolDirectory([]interaction.ToolCandidate{{Name: "lookup", Description: "Open a record"}}))
	refuse := decision.ModelFunc(func(_ context.Context, _ decision.Request) (*decision.Response, error) {
		return &decision.Response{Answers: []decision.Answer{{Name: "lookup", Refusal: &decision.Refusal{}}}}, nil
	})
	for _, names := range [][]string{{"wrong"}, {"lookup", "lookup"}, make([]string, 33), {"lookup"}} {
		search := exampleValue(toolsearch.NewDecision(toolsearch.DecisionConfig{Model: refuse,
			Shortlist: shortlistFunc(func(context.Context, string, interaction.ToolDirectory) ([]string, error) { return names, nil }),
		}))
		if hits, err := search.Search(t.Context(), "lookup", candidates); hits != nil || err == nil {
			t.Fatalf("unexpected matches: %v, %v", hits, err)
		}
	}
	failed := errors.New("judge failed")
	for _, test := range []struct {
		model decision.Model
		want  error
	}{
		{decision.ModelFunc(func(context.Context, decision.Request) (*decision.Response, error) { return nil, failed }), failed},
		{decision.ModelFunc(func(context.Context, decision.Request) (*decision.Response, error) { return &decision.Response{}, nil }), decision.ErrInvalidResponse},
	} {
		search := exampleValue(toolsearch.NewDecision(toolsearch.DecisionConfig{Model: test.model}))
		if _, err := search.Search(t.Context(), "lookup", candidates); !errors.Is(err, test.want) {
			t.Fatalf("judge failure: %v", err)
		}
	}
	if _, err := toolsearch.NewDecision(toolsearch.DecisionConfig{}); err == nil {
		t.Fatal("missing judge was accepted")
	}
	if _, err := toolsearch.NewDecision(toolsearch.DecisionConfig{Model: refuse, Threshold: 2}); err == nil {
		t.Fatal("out-of-range threshold was accepted")
	}
}
