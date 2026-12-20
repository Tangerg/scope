package decision_test

import (
	"context"
	"errors"
	"strings"
	"testing"

	"go.opentelemetry.io/otel/attribute"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	"go.opentelemetry.io/otel/sdk/trace/tracetest"

	coredecision "github.com/Tangerg/scope/core/decision"
	"github.com/Tangerg/scope/core/invocation"
	telemetry "github.com/Tangerg/scope/otel/decision"
)

func TestDecisionObservationRetainsPartialUsageAndDoesNotExportContent(t *testing.T) {
	recorder := tracetest.NewSpanRecorder()
	tracer := sdktrace.NewTracerProvider(sdktrace.WithSpanProcessor(recorder))
	t.Cleanup(func() { _ = tracer.Shutdown(context.Background()) })
	middleware, err := telemetry.NewMiddleware(telemetry.MiddlewareConfig{Provider: "fixture", TracerProvider: tracer})
	if err != nil {
		t.Fatal(err)
	}
	request, err := coredecision.NewRequest([]byte(`"private input"`), []coredecision.Question{{Name: "q", Instructions: "private question", Predicate: &coredecision.PredicateQuestion{}}})
	if err != nil {
		t.Fatal(err)
	}
	response := &coredecision.Response{
		Answers:  []coredecision.Answer{{Name: "q", Refusal: &coredecision.Refusal{Reason: "private refusal"}}},
		Metadata: &coredecision.ResponseMetadata{Model: "fixture", Usage: &coredecision.Usage{OutputTokens: new(int64(0))}},
	}
	wrapped := middleware.Call(coredecision.ModelFunc(func(context.Context, coredecision.Request) (*coredecision.Response, error) { return response, nil }))
	actual, err := wrapped.Call(t.Context(), request)
	if err != nil || actual != response {
		t.Fatalf("response modified: %+v, %v", actual, err)
	}
	wrapped = middleware.Call(coredecision.ModelFunc(func(context.Context, coredecision.Request) (*coredecision.Response, error) {
		return nil, &invocation.Failure{Kind: invocation.FailureUnknown, Cause: errors.New("private failure")}
	}))
	if _, err := wrapped.Call(t.Context(), coredecision.Request{}); invocation.ClassifyFailure(err) != invocation.FailureUnknown {
		t.Fatal(err)
	}
	spans := recorder.Ended()
	if len(spans) != 2 {
		t.Fatalf("spans = %d", len(spans))
	}
	if attrs := attribute.NewSet(spans[0].Attributes()...); !attrs.HasValue("scope.usage.input.known") || !attrs.HasValue("scope.usage.output.known") {
		t.Fatalf("usage presence missing: %+v", attrs)
	} else {
		input, _ := attrs.Value("scope.usage.input.known")
		output, _ := attrs.Value("scope.usage.output.known")
		if input.AsBool() || !output.AsBool() {
			t.Fatalf("known input=%t, known output=%t", input.AsBool(), output.AsBool())
		}
	}
	for _, span := range spans {
		for _, entry := range span.Attributes() {
			if strings.Contains(entry.Value.String(), "private") {
				t.Fatalf("sensitive observation %q", entry.Key)
			}
		}
	}
	if middleware.Call(nil) != nil {
		t.Fatal("nil model was wrapped")
	}
	if _, err := (telemetry.Middleware{}).Call(wrapped).Call(t.Context(), request); !errors.Is(err, telemetry.ErrInvalidConfig) {
		t.Fatal(err)
	}
}
