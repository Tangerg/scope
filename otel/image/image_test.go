package image_test

import (
	"context"
	"errors"
	"testing"

	sdkmetric "go.opentelemetry.io/otel/sdk/metric"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	"go.opentelemetry.io/otel/sdk/trace/tracetest"

	"github.com/Tangerg/scope/core/image"
	otelimage "github.com/Tangerg/scope/otel/image"
	"github.com/Tangerg/scope/otel/internal/spantest"
)

func TestMiddlewarePreservesCallAndDoesNotObservePrompts(t *testing.T) {
	spans := tracetest.NewSpanRecorder()
	traces := sdktrace.NewTracerProvider(sdktrace.WithSampler(sdktrace.AlwaysSample()), sdktrace.WithSpanProcessor(spans))
	meters := sdkmetric.NewMeterProvider()
	t.Cleanup(func() {
		_ = traces.Shutdown(context.Background())
		_ = meters.Shutdown(context.Background())
	})
	middleware, err := otelimage.NewMiddleware(otelimage.MiddlewareConfig{
		Provider: "provider", TracerProvider: traces, MeterProvider: meters,
	})
	if err != nil {
		t.Fatal(err)
	}
	want := &image.Response{}
	model := middleware.Call(image.ModelFunc(func(context.Context, *image.Request) (*image.Response, error) {
		return want, nil
	}))
	request, _ := image.NewRequest("sensitive prompt")
	request.Options.Model = "requested"
	got, err := model.Call(t.Context(), request)
	if err != nil || got != want {
		t.Fatalf("Call = (%p, %v), want (%p, nil)", got, err, want)
	}
	span := spantest.Only(t, spans)
	for _, value := range span.Attributes() {
		if value.Value.AsString() == request.Prompt {
			t.Fatal("image prompt leaked into telemetry")
		}
	}
}

func TestMiddlewareRejectsInvalidConstruction(t *testing.T) {
	if _, err := otelimage.NewMiddleware(otelimage.MiddlewareConfig{}); !errors.Is(err, otelimage.ErrInvalidConfig) {
		t.Fatalf("NewMiddleware error = %v", err)
	}
	middleware, err := otelimage.NewMiddleware(otelimage.MiddlewareConfig{Provider: "provider"})
	if err != nil {
		t.Fatal(err)
	}
	var model image.ModelFunc
	if middleware.Call(model) != nil {
		t.Fatal("a nil model was decorated")
	}
}
