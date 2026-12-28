package text_test

import (
	"testing"

	"github.com/samber/lo"

	"github.com/Tangerg/scope/core/chatclient"
	"github.com/Tangerg/scope/eval"
	"github.com/Tangerg/scope/eval/text"
)

func TestComparisonSeparatesDifferentRubrics(t *testing.T) {
	strict, err := chatclient.ParseTemplate("Strict rubric: only fully relevant answers score above zero. Input={{.Input}} Output={{.Output}}")
	if err != nil {
		t.Fatal(err)
	}
	lenient, err := chatclient.ParseTemplate("Lenient rubric: any topical overlap is sufficient for a high score. Input={{.Input}} Output={{.Output}}")
	if err != nil {
		t.Fatal(err)
	}
	left, err := text.NewAnswerRelevanceEvaluator(text.ModelEvaluatorConfig{ModelID: "test-model-v1", Model: &fakeModel{reply: `{"score":0.2,"feedback":""}`}, PromptTemplate: strict})
	if err != nil {
		t.Fatal(err)
	}
	right, err := text.NewAnswerRelevanceEvaluator(text.ModelEvaluatorConfig{ModelID: "test-model-v1", Model: &fakeModel{reply: `{"score":0.9,"feedback":""}`}, PromptTemplate: lenient})
	if err != nil {
		t.Fatal(err)
	}
	dataset, err := eval.NewDataset("test-fixture", eval.Case[text.AnswerRelevanceSample]{ID: "same-case", Subject: text.AnswerRelevanceSample{Input: "question", Output: "unchanged answer"}})
	if err != nil {
		t.Fatal(err)
	}
	leftSuite, err := eval.NewSuite(eval.SuiteConfig[text.AnswerRelevanceSample]{Assessments: []eval.Assessment[text.AnswerRelevanceSample]{lo.Must(eval.NewAssessment(eval.AssessmentConfig[text.AnswerRelevanceSample]{ID: "relevance", Evaluator: left}))}})
	if err != nil {
		t.Fatal(err)
	}
	rightSuite, err := eval.NewSuite(eval.SuiteConfig[text.AnswerRelevanceSample]{Assessments: []eval.Assessment[text.AnswerRelevanceSample]{lo.Must(eval.NewAssessment(eval.AssessmentConfig[text.AnswerRelevanceSample]{ID: "relevance", Evaluator: right}))}})
	if err != nil {
		t.Fatal(err)
	}
	baseline, err := eval.NewExperiment(eval.ExperimentConfig[text.AnswerRelevanceSample]{Dataset: dataset, Suite: leftSuite})
	if err != nil {
		t.Fatal(err)
	}
	candidate, err := eval.NewExperiment(eval.ExperimentConfig[text.AnswerRelevanceSample]{Dataset: dataset, Suite: rightSuite})
	if err != nil {
		t.Fatal(err)
	}
	b, err := baseline.Run(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	c, err := candidate.Run(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	comparison, err := b.Compare(c)
	if err != nil {
		t.Fatal(err)
	}
	if len(comparison.Metrics) != 2 || comparison.Metrics[0].Baseline == nil ||
		comparison.Metrics[0].Candidate != nil || comparison.Metrics[1].Baseline != nil ||
		comparison.Metrics[1].Candidate == nil {
		t.Fatalf("different rubrics were paired: %#v", comparison.Metrics)
	}
	for _, metric := range comparison.Metrics {
		if metric.ScoreDelta.Matched != 0 || metric.MeasurementDelta.Matched != 0 {
			t.Fatalf("different rubrics produced numeric deltas: %#v", metric)
		}
	}
}
