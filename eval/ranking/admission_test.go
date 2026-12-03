package ranking_test

import (
	"errors"
	"testing"

	"github.com/Tangerg/scope/eval/ranking"
)

func TestRankingRejectsUnencodableCorrelationIdentities(t *testing.T) {
	for _, sample := range []ranking.Sample{
		{Ranking: []string{"\xff"}, Judgments: []ranking.Judgment{{Identity: "valid", Relevance: 1}}},
		{Ranking: []string{"valid"}, Judgments: []ranking.Judgment{{Identity: "\xff", Relevance: 1}}},
	} {
		if validationErr := sample.Validate(); !errors.Is(validationErr, ranking.ErrInvalidSample) {
			t.Fatalf("Validate() = %v", validationErr)
		}
		if _, err := ranking.NewSample(sample.Ranking, sample.Judgments); !errors.Is(err, ranking.ErrInvalidSample) {
			t.Fatalf("NewSample() = %v", err)
		}
	}
	if _, err := ranking.NewSample([]string{"文档\x00é"}, []ranking.Judgment{{Identity: "文档\x00é", Relevance: 1}}); err != nil {
		t.Fatal(err)
	}
}

func TestEvaluateValidatesJudgmentsAndRankingBeyondCutoff(t *testing.T) {
	evaluator, err := ranking.NewEvaluator(ranking.Config{Metric: ranking.MetricRecall, Cutoff: 1})
	if err != nil {
		t.Fatal(err)
	}
	sample, err := ranking.NewSample([]string{"a", "b"}, []ranking.Judgment{
		{Identity: "a", Relevance: 1}, {Identity: "b"},
	})
	if err != nil {
		t.Fatal(err)
	}
	sample.Judgments[1].Relevance = 1
	report, err := evaluator.Evaluate(t.Context(), sample)
	if err != nil || report.Score == nil || *report.Score != 0.5 {
		t.Fatalf("recall with updated judgment = %v, %v", report.Score, err)
	}
	sample.Ranking[1] = "a"
	if _, err := evaluator.Evaluate(t.Context(), sample); !errors.Is(err, ranking.ErrInvalidSample) {
		t.Fatalf("duplicate below cutoff = %v", err)
	}
}
