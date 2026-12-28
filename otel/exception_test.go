package otel_test

import (
	"context"
	"errors"
	"fmt"
	"iter"
	"strings"
	"testing"

	"go.opentelemetry.io/otel/attribute"
	otellog "go.opentelemetry.io/otel/log"
	"go.opentelemetry.io/otel/sdk/metric/metricdata"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"

	"github.com/Tangerg/scope/core/chat"
	"github.com/Tangerg/scope/core/embedding"
	"github.com/Tangerg/scope/core/image"
	"github.com/Tangerg/scope/core/moderation"
	"github.com/Tangerg/scope/core/rerank"
	"github.com/Tangerg/scope/core/speech"
	"github.com/Tangerg/scope/core/transcription"
	otelchat "github.com/Tangerg/scope/otel/chat"
	otelembedding "github.com/Tangerg/scope/otel/embedding"
	otelimage "github.com/Tangerg/scope/otel/image"
	"github.com/Tangerg/scope/otel/internal/spantest"
	otelmoderation "github.com/Tangerg/scope/otel/moderation"
	otelrerank "github.com/Tangerg/scope/otel/rerank"
	otelspeech "github.com/Tangerg/scope/otel/speech"
	oteltranscription "github.com/Tangerg/scope/otel/transcription"
)

func TestModelExceptionsRemainCorrelatedAndContentFree(t *testing.T) {
	calls := []struct {
		name string
		call func(context.Context, *callTelemetry, func() error) error
	}{
		{name: "chat", call: func(ctx context.Context, telemetry *callTelemetry, fail func() error) error {
			middleware, err := otelchat.NewMiddleware(otelchat.MiddlewareConfig{
				Provider:       "provider",
				TracerProvider: telemetry.traces,
				MeterProvider:  telemetry.meters,
				LoggerProvider: telemetry.logs,
			})
			if err != nil {
				return err
			}
			model := chat.ModelFunc(func(context.Context, *chat.Request) (*chat.Response, error) { return nil, fail() })
			wrapped := middleware.Call(model)
			_, err = wrapped.Call(ctx, nil)
			return err
		}},
		{name: "embedding", call: func(ctx context.Context, telemetry *callTelemetry, fail func() error) error {
			middleware, err := otelembedding.NewMiddleware(otelembedding.MiddlewareConfig{
				Provider:       "provider",
				TracerProvider: telemetry.traces,
				MeterProvider:  telemetry.meters,
				LoggerProvider: telemetry.logs,
			})
			if err != nil {
				return err
			}
			model := embedding.ModelFunc(func(context.Context, *embedding.Request) (*embedding.Response, error) { return nil, fail() })
			wrapped := middleware.Call(model)
			_, err = wrapped.Call(ctx, nil)
			return err
		}},
		{name: "image", call: func(ctx context.Context, telemetry *callTelemetry, fail func() error) error {
			middleware, err := otelimage.NewMiddleware(otelimage.MiddlewareConfig{
				Provider:       "provider",
				TracerProvider: telemetry.traces,
				MeterProvider:  telemetry.meters,
				LoggerProvider: telemetry.logs,
			})
			if err != nil {
				return err
			}
			model := image.ModelFunc(func(context.Context, *image.Request) (*image.Response, error) { return nil, fail() })
			wrapped := middleware.Call(model)
			_, err = wrapped.Call(ctx, nil)
			return err
		}},
		{name: "moderation", call: func(ctx context.Context, telemetry *callTelemetry, fail func() error) error {
			middleware, err := otelmoderation.NewMiddleware(otelmoderation.MiddlewareConfig{
				Provider:       "provider",
				TracerProvider: telemetry.traces,
				MeterProvider:  telemetry.meters,
				LoggerProvider: telemetry.logs,
			})
			if err != nil {
				return err
			}
			model := moderation.ModelFunc(func(context.Context, *moderation.Request) (*moderation.Response, error) { return nil, fail() })
			wrapped := middleware.Call(model)
			_, err = wrapped.Call(ctx, nil)
			return err
		}},
		{name: "rerank", call: func(ctx context.Context, telemetry *callTelemetry, fail func() error) error {
			middleware, err := otelrerank.NewMiddleware(otelrerank.MiddlewareConfig{
				Provider:       "provider",
				TracerProvider: telemetry.traces,
				MeterProvider:  telemetry.meters,
				LoggerProvider: telemetry.logs,
			})
			if err != nil {
				return err
			}
			model := rerank.ModelFunc(func(context.Context, *rerank.Request) (*rerank.Response, error) { return nil, fail() })
			wrapped := middleware.Call(model)
			_, err = wrapped.Call(ctx, nil)
			return err
		}},
		{name: "speech", call: func(ctx context.Context, telemetry *callTelemetry, fail func() error) error {
			middleware, err := otelspeech.NewMiddleware(otelspeech.MiddlewareConfig{
				Provider:       "provider",
				TracerProvider: telemetry.traces,
				MeterProvider:  telemetry.meters,
				LoggerProvider: telemetry.logs,
			})
			if err != nil {
				return err
			}
			model := speech.ModelFunc(func(context.Context, *speech.Request) (*speech.Response, error) { return nil, fail() })
			wrapped := middleware.Call(model)
			_, err = wrapped.Call(ctx, nil)
			return err
		}},
		{name: "transcription", call: func(ctx context.Context, telemetry *callTelemetry, fail func() error) error {
			middleware, err := oteltranscription.NewMiddleware(oteltranscription.MiddlewareConfig{
				Provider:       "provider",
				TracerProvider: telemetry.traces,
				MeterProvider:  telemetry.meters,
				LoggerProvider: telemetry.logs,
			})
			if err != nil {
				return err
			}
			model := transcription.ModelFunc(func(context.Context, *transcription.Request) (*transcription.Response, error) {
				return nil, fail()
			})
			wrapped := middleware.Call(model)
			_, err = wrapped.Call(ctx, nil)
			return err
		}},
		{name: "chat stream", call: func(ctx context.Context, telemetry *callTelemetry, fail func() error) error {
			middleware, err := otelchat.NewMiddleware(otelchat.MiddlewareConfig{
				Provider:       "provider",
				TracerProvider: telemetry.traces,
				MeterProvider:  telemetry.meters,
				LoggerProvider: telemetry.logs,
			})
			if err != nil {
				return err
			}
			streamer := chat.StreamerFunc(func(context.Context, *chat.Request) iter.Seq2[*chat.ResponseDelta, error] {
				return func(yield func(*chat.ResponseDelta, error) bool) { yield(nil, fail()) }
			})
			wrapped := middleware.Stream(streamer)
			for _, streamErr := range wrapped.Stream(ctx, nil) {
				if streamErr != nil {
					return streamErr
				}
			}
			return nil
		}},
		{name: "speech stream", call: func(ctx context.Context, telemetry *callTelemetry, fail func() error) error {
			middleware, err := otelspeech.NewMiddleware(otelspeech.MiddlewareConfig{
				Provider:       "provider",
				TracerProvider: telemetry.traces,
				MeterProvider:  telemetry.meters,
				LoggerProvider: telemetry.logs,
			})
			if err != nil {
				return err
			}
			streamer := speech.StreamerFunc(func(context.Context, *speech.Request) iter.Seq2[*speech.Response, error] {
				return func(yield func(*speech.Response, error) bool) { yield(nil, fail()) }
			})
			wrapped := middleware.Stream(streamer)
			for _, streamErr := range wrapped.Stream(ctx, nil) {
				if streamErr != nil {
					return streamErr
				}
			}
			return nil
		}},
	}
	failures := []callFailure{
		{name: "provider", err: errors.New(privatePayload), classification: "*errors.errorString"},
		{name: "panic", err: errors.New(privatePayload), panics: true, classification: "panic"},
		{name: "canceled", err: fmt.Errorf("%s: %w", privatePayload, context.Canceled), classification: "context.canceled"},
	}
	for _, call := range calls {
		for _, failure := range failures {
			t.Run(call.name+"/"+failure.name, func(t *testing.T) {
				telemetry := newCallTelemetry(t)
				ctx, cancel := context.WithCancel(t.Context())
				defer cancel()
				if errors.Is(failure.err, context.Canceled) {
					cancel()
				}
				failure.checkCaller(t, func() error { return call.call(ctx, telemetry, failure.fail) })

				span := spantest.Only(t, telemetry.spans)
				failure.checkDuration(t, telemetry)
				failure.checkSpan(t, span)
				failure.checkLog(t, telemetry, span)
			})
		}
	}
}

// privatePayload stands for what a provider may put into an error and nobody may export.
const privatePayload = "private-provider-payload"

// callFailure is one way for a model call to fail.
type callFailure struct {
	name           string
	err            error
	panics         bool
	classification string
}

func (c callFailure) fail() error {
	if c.panics {
		panic(c.err)
	}
	return c.err
}

func (c callFailure) checkCaller(t *testing.T, call func() error) {
	t.Helper()
	var panicked any
	var err error
	func() {
		defer func() { panicked = recover() }()
		err = call()
	}()
	if c.panics {
		if panicked != any(c.err) || err != nil {
			t.Fatalf("panic/error = (%v, %v), want original panic", panicked, err)
		}
	} else if panicked != nil || !errors.Is(err, c.err) {
		t.Fatalf("panic/error = (%v, %v), want original provider error", panicked, err)
	}
}

func (c callFailure) checkDuration(t *testing.T, telemetry *callTelemetry) {
	t.Helper()
	var durations uint64
	for _, scope := range telemetry.metrics(t).ScopeMetrics {
		for _, observed := range scope.Metrics {
			if observed.Name != "gen_ai.client.operation.duration" {
				continue
			}
			for _, point := range observed.Data.(metricdata.Histogram[float64]).DataPoints {
				durations += point.Count
				classification, _ := point.Attributes.Value("error.type")
				if classification.AsString() != c.classification {
					t.Errorf("duration error.type = %q, want %q", classification.AsString(), c.classification)
				}
			}
		}
	}
	if durations != 1 {
		t.Fatalf("duration records = %d, want 1", durations)
	}
}

func (c callFailure) checkSpan(t *testing.T, span sdktrace.ReadOnlySpan) {
	t.Helper()
	if strings.Contains(span.Status().Description, privatePayload) {
		t.Error("raw error leaked through span status")
	}
	attributes := attribute.NewSet(span.Attributes()...)
	value, found := attributes.Value("error.type")
	if !found || value.AsString() != c.classification {
		t.Errorf("span error.type = %v, want %s", value, c.classification)
	}
	for _, event := range span.Events() {
		if event.Time.Before(span.StartTime()) || event.Time.After(span.EndTime()) {
			t.Error("exception event timestamp is outside the observed call")
		}
		for _, entry := range event.Attributes {
			if entry.Key == "exception.message" || strings.Contains(entry.Value.String(), privatePayload) {
				t.Errorf("raw error exported in event attribute %s", entry.Key)
			}
		}
	}
}

func (c callFailure) checkLog(t *testing.T, telemetry *callTelemetry, span sdktrace.ReadOnlySpan) {
	t.Helper()
	if len(telemetry.exporter.records) != 1 {
		t.Fatalf("exception logs = %d, want 1", len(telemetry.exporter.records))
	}
	record := telemetry.exporter.records[0]
	if record.EventName() != "gen_ai.client.operation.exception" || record.Severity() != otellog.SeverityWarn {
		t.Errorf("event/severity = %q/%v", record.EventName(), record.Severity())
	}
	if record.TraceID() != span.SpanContext().TraceID() || record.SpanID() != span.SpanContext().SpanID() {
		t.Error("exception log is not correlated with the failed model span")
	}
	if record.Timestamp().Before(span.StartTime()) || record.Timestamp().After(span.EndTime()) {
		t.Error("exception log timestamp is outside the observed call")
	}
	if record.Body().Type() != attribute.EMPTY {
		t.Error("exception record contains unclassified content")
	}
	var attributes []attribute.KeyValue
	record.WalkAttributes(func(value attribute.KeyValue) bool {
		attributes = append(attributes, value)
		return true
	})
	if len(attributes) != 1 || attributes[0].Key != "exception.type" || attributes[0].Value.AsString() != c.classification {
		t.Errorf("exception attributes = %v", attributes)
	}
}
