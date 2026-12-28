package slog_test

import (
	"context"
	"log/slog"

	"go.opentelemetry.io/otel"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"

	otelslog "github.com/Tangerg/scope/otel/slog"
)

func ExampleNewSpanExporter() {
	provider := sdktrace.NewTracerProvider(
		sdktrace.WithSyncer(otelslog.NewSpanExporter(slog.Default())),
	)
	defer func() { _ = provider.Shutdown(context.Background()) }()
	otel.SetTracerProvider(provider)
}
