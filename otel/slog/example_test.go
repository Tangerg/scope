package slog_test

import (
	"context"
	stdslog "log/slog"

	"go.opentelemetry.io/otel"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"

	"github.com/Tangerg/scope/otel/slog"
)

func ExampleNewSpanExporter() {
	provider := sdktrace.NewTracerProvider(
		sdktrace.WithSyncer(slog.NewSpanExporter(stdslog.Default())),
	)
	defer func() { _ = provider.Shutdown(context.Background()) }()
	otel.SetTracerProvider(provider)
}
