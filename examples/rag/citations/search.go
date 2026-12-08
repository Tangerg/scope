package main

import (
	"cmp"
	"context"
	jsonv2 "encoding/json/v2"
	"slices"
	"strings"
	"unicode"

	"github.com/Tangerg/scope/core/decision"
	"github.com/Tangerg/scope/core/rerank"
	"github.com/Tangerg/scope/rag"
	decisionrag "github.com/Tangerg/scope/rag/decision"
	ragrerank "github.com/Tangerg/scope/rag/rerank"
)

func returnPolicySearch(retrieve rag.Retriever) (rag.Retriever, error) {
	filter, err := decisionrag.NewFilter(decisionrag.FilterConfig{Model: decision.ModelFunc(appliesToReturns), Threshold: 0.5})
	if err != nil {
		return nil, err
	}
	rank, err := ragrerank.NewRefiner(ragrerank.RefinerConfig{Model: rerank.ModelFunc(rankPassages)})
	if err != nil {
		return nil, err
	}
	refined, err := rag.Refine(retrieve, filter, rank)
	if err != nil {
		return nil, err
	}
	// Only the search query uses the catalog's terminology. Generation still
	// sees the user's original question alongside the surviving evidence.
	return rag.Transform(refined, rag.TransformerFunc(func(_ context.Context, query rag.Query) (rag.Query, error) {
		return rag.NewQuery(strings.ReplaceAll(strings.ToLower(query.Text()), "send back", "return"))
	}))
}

// This offline Decision binding selects the policy subject before ranking.
// A native decision.Model can serve the same filter without changing the pipeline.
func appliesToReturns(_ context.Context, request *decision.Request) (*decision.Response, error) {
	var input struct {
		Query     string   `json:"query"`
		Documents []string `json:"documents"`
	}
	if err := jsonv2.Unmarshal(request.Input, &input); err != nil {
		return nil, err
	}
	answers := make([]decision.Answer, len(input.Documents))
	for i, doc := range input.Documents {
		var probability decision.Probability
		if strings.Contains(input.Query, "return") && strings.Contains(strings.ToLower(doc), "return") {
			probability = 1
		}
		answers[i] = decision.Answer{Name: request.Questions[i].Name, Predicate: &probability}
	}
	return decision.NewResponse(answers, nil)
}

// Rank the retained passages by word overlap, with retrieval order breaking ties.
func rankPassages(_ context.Context, request *rerank.Request) (*rerank.Response, error) {
	words := strings.FieldsFunc(strings.ToLower(request.Query), func(r rune) bool { return !unicode.IsLetter(r) })
	results := make([]*rerank.Result, len(request.Documents))
	for i, doc := range request.Documents {
		text := strings.ToLower(doc)
		var score rerank.Score
		for _, word := range words {
			if len(word) > 2 && strings.Contains(text, word) {
				score++
			}
		}
		results[i] = &rerank.Result{Index: i, Score: score}
	}
	slices.SortStableFunc(results, func(a, b *rerank.Result) int { return cmp.Compare(b.Score, a.Score) })
	return rerank.NewResponse(results[:request.Options.ResultLimit(len(results))], nil)
}
