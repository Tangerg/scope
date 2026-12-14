package slog

import (
	"bytes"
	"context"
	"errors"
	stdslog "log/slog"
	"testing"

	"go.opentelemetry.io/otel/attribute"
	otellog "go.opentelemetry.io/otel/log"
	sdklog "go.opentelemetry.io/otel/sdk/log"
)

// The otelslog bridge asks Enabled before building a record, so a provider
// that reports false here drops every record before export.
func TestLogExporterIsEnabledBehindAProvider(t *testing.T) {
	provider := sdklog.NewLoggerProvider(
		sdklog.WithProcessor(sdklog.NewSimpleProcessor(NewLogExporter(stdslog.Default()))),
	)
	t.Cleanup(func() { _ = provider.Shutdown(context.Background()) })

	if !provider.Logger("test/scope").Enabled(t.Context(), otellog.EnabledParameters{Severity: otellog.SeverityInfo}) {
		t.Fatal("Logger.Enabled returned false for a SimpleProcessor provider")
	}
}

func TestLogExporterLifecycle(t *testing.T) {
	var output bytes.Buffer
	exporter := NewLogExporter(stdslog.New(stdslog.NewTextHandler(&output, nil)))
	canceled, cancel := context.WithCancel(t.Context())
	cancel()

	if err := exporter.Export(canceled, nil); !errors.Is(err, context.Canceled) {
		t.Fatalf("Export canceled error = %v", err)
	}
	if err := exporter.ForceFlush(canceled); !errors.Is(err, context.Canceled) {
		t.Fatalf("ForceFlush canceled error = %v", err)
	}
	if err := exporter.Shutdown(canceled); !errors.Is(err, context.Canceled) {
		t.Fatalf("Shutdown canceled error = %v", err)
	}
	if err := exporter.Shutdown(t.Context()); err != nil {
		t.Fatal(err)
	}

	var record sdklog.Record
	record.SetBody(attribute.StringValue("must not be exported"))
	for _, ctx := range []context.Context{t.Context(), canceled} {
		if err := exporter.Export(ctx, []sdklog.Record{record}); !errors.Is(err, sdklog.ErrExporterShutdown) {
			t.Fatalf("Export after shutdown = %v, want sdklog.ErrExporterShutdown", err)
		}
	}
	if output.Len() != 0 {
		t.Fatalf("Export after shutdown wrote %q", output.String())
	}
	for _, ctx := range []context.Context{t.Context(), canceled} {
		if err := exporter.ForceFlush(ctx); err != nil {
			t.Fatalf("ForceFlush after shutdown = %v, want nil", err)
		}
		if err := exporter.Shutdown(ctx); err != nil {
			t.Fatalf("Shutdown after shutdown = %v, want nil", err)
		}
	}
}
