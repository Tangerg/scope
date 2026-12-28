package otel_test

import (
	"context"
	"testing"

	sdklog "go.opentelemetry.io/otel/sdk/log"
	sdkmetric "go.opentelemetry.io/otel/sdk/metric"
	"go.opentelemetry.io/otel/sdk/metric/metricdata"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	"go.opentelemetry.io/otel/sdk/trace/tracetest"
)

// callTelemetry is what a middleware exports to, with what has arrived there.
type callTelemetry struct {
	traces *sdktrace.TracerProvider
	meters *sdkmetric.MeterProvider
	logs   *sdklog.LoggerProvider

	spans    *tracetest.SpanRecorder
	reader   *sdkmetric.ManualReader
	exporter *exceptionLogExporter
}

func newCallTelemetry(t *testing.T) *callTelemetry {
	t.Helper()
	spans := tracetest.NewSpanRecorder()
	reader := sdkmetric.NewManualReader()
	exporter := new(exceptionLogExporter)
	telemetry := &callTelemetry{
		traces:   sdktrace.NewTracerProvider(sdktrace.WithSampler(sdktrace.AlwaysSample()), sdktrace.WithSpanProcessor(spans)),
		meters:   sdkmetric.NewMeterProvider(sdkmetric.WithReader(reader)),
		logs:     sdklog.NewLoggerProvider(sdklog.WithProcessor(sdklog.NewSimpleProcessor(exporter))),
		spans:    spans,
		reader:   reader,
		exporter: exporter,
	}
	t.Cleanup(func() {
		for _, shutdown := range []func(context.Context) error{telemetry.traces.Shutdown, telemetry.meters.Shutdown, telemetry.logs.Shutdown} {
			if err := shutdown(context.Background()); err != nil {
				t.Error(err)
			}
		}
	})
	return telemetry
}

func (c *callTelemetry) metrics(t *testing.T) metricdata.ResourceMetrics {
	t.Helper()
	var metrics metricdata.ResourceMetrics
	if err := c.reader.Collect(t.Context(), &metrics); err != nil {
		t.Fatal(err)
	}
	return metrics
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
