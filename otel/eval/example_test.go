package eval_test

import (
	"context"
	"fmt"

	"github.com/samber/lo"

	"github.com/Tangerg/scope/eval"
	oteleval "github.com/Tangerg/scope/otel/eval"
)

func ExampleMiddleware_Evaluate() {
	middleware, err := oteleval.NewMiddleware[string](oteleval.MiddlewareConfig{})
	if err != nil {
		panic(err)
	}
	metric, err := eval.NewMetric(eval.MetricConfig{Namespace: "text", Name: "correctness"})
	if err != nil {
		panic(err)
	}
	score, err := eval.NewScore(0.9)
	if err != nil {
		panic(err)
	}
	report := eval.Report{
		Metric:   metric,
		Decision: &eval.Decision{Policy: eval.Policy{Name: "correctness"}, Verdict: eval.VerdictPass},
		Score:    &score,
	}
	assessment := middleware.Evaluate(lo.Must(eval.NewAssessment(eval.AssessmentConfig[string]{
		ID: "correctness",
		Evaluator: eval.EvaluatorFunc[string](func(context.Context, string) (eval.Report, error) {
			return report, nil
		}),
	})))
	got, err := assessment.Evaluate(context.Background(), "the answer under test")
	if err != nil {
		panic(err)
	}
	fmt.Println(got.Decision.Verdict == eval.VerdictPass)
	// Output:
	// true
}
