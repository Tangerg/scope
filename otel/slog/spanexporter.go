package slog

import (
	"context"
	"log/slog"
	"sync/atomic"

	"go.opentelemetry.io/otel/codes"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
)

// SpanExporter writes each finished span as one slog record, at the error level
// if the span failed.
type SpanExporter struct {
	logger   *slog.Logger
	shutdown atomic.Bool
}

func NewSpanExporter(logger *slog.Logger) *SpanExporter {
	if logger == nil {
		logger = slog.Default()
	}
	return &SpanExporter{logger: logger}
}

// ExportSpans does nothing after Shutdown.
func (s *SpanExporter) ExportSpans(ctx context.Context, spans []sdktrace.ReadOnlySpan) error {
	if s.shutdown.Load() {
		return nil
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	for _, span := range spans {
		if err := ctx.Err(); err != nil {
			return err
		}
		if s.shutdown.Load() {
			return nil
		}
		attrs := make([]slog.Attr, 0, 7)

		sc := span.SpanContext()
		attrs = append(attrs,
			slog.String(traceIDKey, sc.TraceID().String()),
			slog.String(spanIDKey, sc.SpanID().String()),
			slog.String(spanNameKey, span.Name()),
			slog.Duration(durationKey, span.EndTime().Sub(span.StartTime())),
		)

		if parent := span.Parent(); parent.HasSpanID() {
			attrs = append(attrs, slog.String(parentSpanIDKey, parent.SpanID().String()))
		}

		attributes := make([]slog.Attr, 0, len(span.Attributes()))
		for _, kv := range span.Attributes() {
			attributes = append(attributes, attributeToSlog(kv))
		}
		attrs = append(attrs, slog.GroupAttrs(attributesKey, attributes...))

		if evs := span.Events(); len(evs) > 0 {
			names := make([]string, len(evs))
			for i, ev := range evs {
				names[i] = ev.Name
			}
			attrs = append(attrs, slog.Any(eventsKey, names))
		}

		level := slog.LevelInfo
		msg := "span"
		if status := span.Status(); status.Code == codes.Error {
			level = slog.LevelError
			if status.Description != "" {
				msg = "span (error): " + status.Description
			} else {
				msg = "span (error)"
			}
		}

		s.logger.LogAttrs(ctx, level, msg, attrs...)
	}
	return nil
}

func (s *SpanExporter) Shutdown(ctx context.Context) error {
	if s.shutdown.Load() {
		return nil
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	s.shutdown.Store(true)
	return nil
}
