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
	"go.opentelemetry.io/otel/metric"
	sdklog "go.opentelemetry.io/otel/sdk/log"
	sdkmetric "go.opentelemetry.io/otel/sdk/metric"
	"go.opentelemetry.io/otel/sdk/metric/metricdata"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	"go.opentelemetry.io/otel/sdk/trace/tracetest"
	"go.opentelemetry.io/otel/trace"

	"github.com/Tangerg/scope/core/chat"
	otelchat "github.com/Tangerg/scope/otel/chat"

	"github.com/Tangerg/scope/core/embedding"
	otelembedding "github.com/Tangerg/scope/otel/embedding"

	"github.com/Tangerg/scope/core/image"
	otelimage "github.com/Tangerg/scope/otel/image"

	"github.com/Tangerg/scope/core/moderation"
	otelmoderation "github.com/Tangerg/scope/otel/moderation"

	"github.com/Tangerg/scope/core/rerank"
	otelrerank "github.com/Tangerg/scope/otel/rerank"

	"github.com/Tangerg/scope/core/speech"
	otelspeech "github.com/Tangerg/scope/otel/speech"

	"github.com/Tangerg/scope/core/transcription"
	oteltranscription "github.com/Tangerg/scope/otel/transcription"
)

func TestModelExceptionsRemainCorrelatedAndContentFree(t *testing.T) {
	calls := []struct {
		name string
		call func(context.Context, trace.TracerProvider, otellog.LoggerProvider, metric.MeterProvider, func() error) error
	}{
		{name: "chat", call: func(ctx context.Context, tracerProvider trace.TracerProvider, loggerProvider otellog.LoggerProvider, meterProvider metric.MeterProvider, fail func() error) error {
			middleware, err := otelchat.NewMiddleware(otelchat.MiddlewareConfig{Provider: "provider", TracerProvider: tracerProvider, LoggerProvider: loggerProvider, MeterProvider: meterProvider})
			if err != nil {
				return err
			}
			model := chat.ModelFunc(func(context.Context, *chat.Request) (*chat.Response, error) { return nil, fail() })
			wrapped := middleware.Call(model)
			_, err = wrapped.Call(ctx, nil)
			return err
		}},
		{name: "embedding", call: func(ctx context.Context, tracerProvider trace.TracerProvider, loggerProvider otellog.LoggerProvider, meterProvider metric.MeterProvider, fail func() error) error {
			middleware, err := otelembedding.NewMiddleware(otelembedding.MiddlewareConfig{Provider: "provider", TracerProvider: tracerProvider, LoggerProvider: loggerProvider, MeterProvider: meterProvider})
			if err != nil {
				return err
			}
			model := embedding.ModelFunc(func(context.Context, *embedding.Request) (*embedding.Response, error) { return nil, fail() })
			wrapped := middleware.Call(model)
			_, err = wrapped.Call(ctx, nil)
			return err
		}},
		{name: "image", call: func(ctx context.Context, tracerProvider trace.TracerProvider, loggerProvider otellog.LoggerProvider, meterProvider metric.MeterProvider, fail func() error) error {
			middleware, err := otelimage.NewMiddleware(otelimage.MiddlewareConfig{Provider: "provider", TracerProvider: tracerProvider, LoggerProvider: loggerProvider, MeterProvider: meterProvider})
			if err != nil {
				return err
			}
			model := image.ModelFunc(func(context.Context, *image.Request) (*image.Response, error) { return nil, fail() })
			wrapped := middleware.Call(model)
			_, err = wrapped.Call(ctx, nil)
			return err
		}},
		{name: "moderation", call: func(ctx context.Context, tracerProvider trace.TracerProvider, loggerProvider otellog.LoggerProvider, meterProvider metric.MeterProvider, fail func() error) error {
			middleware, err := otelmoderation.NewMiddleware(otelmoderation.MiddlewareConfig{Provider: "provider", TracerProvider: tracerProvider, LoggerProvider: loggerProvider, MeterProvider: meterProvider})
			if err != nil {
				return err
			}
			model := moderation.ModelFunc(func(context.Context, *moderation.Request) (*moderation.Response, error) { return nil, fail() })
			wrapped := middleware.Call(model)
			_, err = wrapped.Call(ctx, nil)
			return err
		}},
		{name: "rerank", call: func(ctx context.Context, tracerProvider trace.TracerProvider, loggerProvider otellog.LoggerProvider, meterProvider metric.MeterProvider, fail func() error) error {
			middleware, err := otelrerank.NewMiddleware(otelrerank.MiddlewareConfig{Provider: "provider", TracerProvider: tracerProvider, LoggerProvider: loggerProvider, MeterProvider: meterProvider})
			if err != nil {
				return err
			}
			model := rerank.ModelFunc(func(context.Context, *rerank.Request) (*rerank.Response, error) { return nil, fail() })
			wrapped := middleware.Call(model)
			_, err = wrapped.Call(ctx, nil)
			return err
		}},
		{name: "speech", call: func(ctx context.Context, tracerProvider trace.TracerProvider, loggerProvider otellog.LoggerProvider, meterProvider metric.MeterProvider, fail func() error) error {
			middleware, err := otelspeech.NewMiddleware(otelspeech.MiddlewareConfig{Provider: "provider", TracerProvider: tracerProvider, LoggerProvider: loggerProvider, MeterProvider: meterProvider})
			if err != nil {
				return err
			}
			model := speech.ModelFunc(func(context.Context, *speech.Request) (*speech.Response, error) { return nil, fail() })
			wrapped := middleware.Call(model)
			_, err = wrapped.Call(ctx, nil)
			return err
		}},
		{name: "transcription", call: func(ctx context.Context, tracerProvider trace.TracerProvider, loggerProvider otellog.LoggerProvider, meterProvider metric.MeterProvider, fail func() error) error {
			middleware, err := oteltranscription.NewMiddleware(oteltranscription.MiddlewareConfig{Provider: "provider", TracerProvider: tracerProvider, LoggerProvider: loggerProvider, MeterProvider: meterProvider})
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
		{name: "chat stream", call: func(ctx context.Context, tracerProvider trace.TracerProvider, loggerProvider otellog.LoggerProvider, meterProvider metric.MeterProvider, fail func() error) error {
			middleware, err := otelchat.NewMiddleware(otelchat.MiddlewareConfig{Provider: "provider", TracerProvider: tracerProvider, LoggerProvider: loggerProvider, MeterProvider: meterProvider})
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
		{name: "speech stream", call: func(ctx context.Context, tracerProvider trace.TracerProvider, loggerProvider otellog.LoggerProvider, meterProvider metric.MeterProvider, fail func() error) error {
			middleware, err := otelspeech.NewMiddleware(otelspeech.MiddlewareConfig{Provider: "provider", TracerProvider: tracerProvider, LoggerProvider: loggerProvider, MeterProvider: meterProvider})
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
	for _, call := range calls {
		t.Run(call.name, func(t *testing.T) {
			for _, failure := range []struct {
				name           string
				err            error
				classification string
				panics         bool
			}{
				{name: "provider", err: errors.New("private-provider-payload"), classification: "*errors.errorString"},
				{name: "panic", err: errors.New("private-provider-payload"), classification: "panic", panics: true},
				{name: "canceled", err: fmt.Errorf("private-provider-payload: %w", context.Canceled), classification: "context.canceled"},
			} {
				t.Run(failure.name, func(t *testing.T) {
					spans := tracetest.NewSpanRecorder()
					tracerProvider := sdktrace.NewTracerProvider(sdktrace.WithSampler(sdktrace.AlwaysSample()), sdktrace.WithSpanProcessor(spans))
					exporter := new(exceptionLogExporter)
					loggerProvider := sdklog.NewLoggerProvider(sdklog.WithProcessor(sdklog.NewSimpleProcessor(exporter)))
					reader := sdkmetric.NewManualReader()
					meterProvider := sdkmetric.NewMeterProvider(sdkmetric.WithReader(reader))
					t.Cleanup(func() {
						if err := tracerProvider.Shutdown(context.Background()); err != nil {
							t.Error(err)
						}
						if err := meterProvider.Shutdown(context.Background()); err != nil {
							t.Error(err)
						}
						if err := loggerProvider.Shutdown(context.Background()); err != nil {
							t.Error(err)
						}
					})
					ctx, cancel := context.WithCancel(t.Context())
					defer cancel()
					if errors.Is(failure.err, context.Canceled) {
						cancel()
					}
					var panicked any
					var callErr error
					func() {
						defer func() { panicked = recover() }()
						callErr = call.call(ctx, tracerProvider, loggerProvider, meterProvider, func() error {
							if failure.panics {
								panic(failure.err)
							}
							return failure.err
						})
					}()
					if failure.panics {
						if panicked != any(failure.err) || callErr != nil {
							t.Fatalf("panic/error = (%v, %v), want original panic", panicked, callErr)
						}
					} else if panicked != nil || !errors.Is(callErr, failure.err) {
						t.Fatalf("panic/error = (%v, %v), want original provider error", panicked, callErr)
					}
					var metrics metricdata.ResourceMetrics
					if err := reader.Collect(t.Context(), &metrics); err != nil {
						t.Fatal(err)
					}
					var durations uint64
					for _, scope := range metrics.ScopeMetrics {
						for _, observed := range scope.Metrics {
							if observed.Name != "gen_ai.client.operation.duration" {
								continue
							}
							for _, point := range observed.Data.(metricdata.Histogram[float64]).DataPoints {
								durations += point.Count
								classification, _ := point.Attributes.Value("error.type")
								if classification.AsString() != failure.classification {
									t.Errorf("duration error.type = %q, want %q", classification.AsString(), failure.classification)
								}
							}
						}
					}
					if durations != 1 {
						t.Fatalf("duration records = %d, want 1", durations)
					}
					ended := spans.Ended()
					if len(ended) != 1 {
						t.Fatalf("spans = %d, want 1", len(ended))
					}
					span := ended[0]
					if strings.Contains(span.Status().Description, "private-provider-payload") {
						t.Error("raw error leaked through span status")
					}
					attributes := attribute.NewSet(span.Attributes()...)
					value, found := attributes.Value("error.type")
					if !found || value.AsString() != failure.classification {
						t.Errorf("span error.type = %v, want %s", value, failure.classification)
					}
					for _, event := range span.Events() {
						if event.Time.Before(span.StartTime()) || event.Time.After(span.EndTime()) {
							t.Error("exception event timestamp is outside the observed call")
						}
						for _, entry := range event.Attributes {
							if entry.Key == "exception.message" || strings.Contains(entry.Value.String(), "private-provider-payload") {
								t.Errorf("raw error exported in event attribute %s", entry.Key)
							}
						}
					}
					if len(exporter.records) != 1 {
						t.Fatalf("exception logs = %d, want 1", len(exporter.records))
					}
					record := exporter.records[0]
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
					var logAttributes []attribute.KeyValue
					record.WalkAttributes(func(value attribute.KeyValue) bool { logAttributes = append(logAttributes, value); return true })
					if len(logAttributes) != 1 || logAttributes[0].Key != "exception.type" || logAttributes[0].Value.AsString() != failure.classification {
						t.Errorf("exception attributes = %v", logAttributes)
					}
				})
			}
		})
	}
}

type exceptionLogExporter struct{ records []sdklog.Record }

func (e *exceptionLogExporter) Export(ctx context.Context, records []sdklog.Record) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	for _, record := range records {
		e.records = append(e.records, record.Clone())
	}
	return nil
}

func (*exceptionLogExporter) Shutdown(context.Context) error   { return nil }
func (*exceptionLogExporter) ForceFlush(context.Context) error { return nil }
