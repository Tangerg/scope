package speech_test

import (
	"context"
	"errors"
	"iter"
	"testing"

	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/codes"
	sdkmetric "go.opentelemetry.io/otel/sdk/metric"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	"go.opentelemetry.io/otel/sdk/trace/tracetest"

	"github.com/Tangerg/scope/core/speech"
	"github.com/Tangerg/scope/otel/internal/spantest"
	otelspeech "github.com/Tangerg/scope/otel/speech"
)

func TestStreamRemainsLazyAndDoesNotObserveContent(t *testing.T) {
	spans := tracetest.NewSpanRecorder()
	traces := sdktrace.NewTracerProvider(sdktrace.WithSampler(sdktrace.AlwaysSample()), sdktrace.WithSpanProcessor(spans))
	meters := sdkmetric.NewMeterProvider()
	t.Cleanup(func() {
		_ = traces.Shutdown(context.Background())
		_ = meters.Shutdown(context.Background())
	})
	middleware, err := otelspeech.NewMiddleware(otelspeech.MiddlewareConfig{
		Provider: "provider", TracerProvider: traces, MeterProvider: meters,
	})
	if err != nil {
		t.Fatal(err)
	}
	started := false
	streamer := middleware.Stream(speech.StreamerFunc(func(context.Context, *speech.Request) iter.Seq2[*speech.Response, error] {
		started = true
		return func(yield func(*speech.Response, error) bool) {
			yield(&speech.Response{
				Output:   &speech.Output{MIME: "audio/mpeg", Audio: []byte("sensitive audio")},
				Metadata: &speech.ResponseMetadata{Model: "served"},
			}, nil)
		}
	}))
	request, _ := speech.NewRequest("sensitive text")
	request.Options.Model = "requested"
	sequence := streamer.Stream(t.Context(), request)
	if started || len(spans.Ended()) != 0 {
		t.Fatal("stream began before iteration")
	}
	for response, streamErr := range sequence {
		if streamErr != nil || response == nil {
			t.Fatalf("Stream yielded (%v, %v)", response, streamErr)
		}
		break
	}
	if !started {
		t.Fatal("iteration did not start the stream")
	}
	span := spantest.Only(t, spans)
	attributes := attribute.NewSet(span.Attributes()...)
	model, _ := attributes.Value("gen_ai.response.model")
	if model.AsString() != "served" {
		t.Fatalf("observed response model = %q, want served", model.AsString())
	}
	for _, value := range span.Attributes() {
		if value.Value.AsString() == request.Text || value.Value.AsString() == "sensitive audio" {
			t.Fatal("speech content leaked into telemetry")
		}
	}
}

func TestMiddlewareRejectsMissingCapabilities(t *testing.T) {
	middleware, err := otelspeech.NewMiddleware(otelspeech.MiddlewareConfig{Provider: "provider"})
	if err != nil {
		t.Fatal(err)
	}
	var model speech.ModelFunc
	if middleware.Call(model) != nil {
		t.Fatal("a nil model was decorated")
	}
	var streamer speech.StreamerFunc
	if middleware.Stream(streamer) != nil {
		t.Fatal("a nil streamer was decorated")
	}
}

func TestStreamReportsNilSequenceAsInvalidStreamer(t *testing.T) {
	spans := tracetest.NewSpanRecorder()
	traces := sdktrace.NewTracerProvider(sdktrace.WithSampler(sdktrace.AlwaysSample()), sdktrace.WithSpanProcessor(spans))
	t.Cleanup(func() { _ = traces.Shutdown(context.Background()) })
	middleware, err := otelspeech.NewMiddleware(otelspeech.MiddlewareConfig{
		Provider: "provider", TracerProvider: traces, MeterProvider: sdkmetric.NewMeterProvider(),
	})
	if err != nil {
		t.Fatal(err)
	}
	streamer := middleware.Stream(speech.StreamerFunc(func(context.Context, *speech.Request) iter.Seq2[*speech.Response, error] {
		return nil
	}))
	request, _ := speech.NewRequest("text")
	var yielded []error
	for response, streamErr := range streamer.Stream(t.Context(), request) {
		if response != nil {
			t.Fatalf("Stream yielded response %v", response)
		}
		yielded = append(yielded, streamErr)
	}
	if len(yielded) != 1 || !errors.Is(yielded[0], otelspeech.ErrInvalidStreamer) {
		t.Fatalf("Stream errors = %v, want one ErrInvalidStreamer", yielded)
	}
	span := spantest.Only(t, spans)
	attributes := attribute.NewSet(span.Attributes()...)
	errorType, _ := attributes.Value("error.type")
	if span.Status().Code != codes.Error || errorType.AsString() != "otel.speech.invalid_streamer" {
		t.Fatalf("status/error.type = %v/%q, want an error of otel.speech.invalid_streamer", span.Status(), errorType.AsString())
	}
}
