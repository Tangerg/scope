package slog

import (
	"context"
	stdslog "log/slog"
	"sync/atomic"

	"go.opentelemetry.io/otel/attribute"
	otellog "go.opentelemetry.io/otel/log"
	sdklog "go.opentelemetry.io/otel/sdk/log"
)

// LogExporter writes each log record as one slog record. Its logger must not
// feed the same LoggerProvider, or every record causes another.
type LogExporter struct {
	logger   *stdslog.Logger
	shutdown atomic.Bool
}

func NewLogExporter(logger *stdslog.Logger) *LogExporter {
	if logger == nil {
		logger = stdslog.Default()
	}
	return &LogExporter{logger: logger}
}

// Export returns [sdklog.ErrExporterShutdown] after Shutdown.
func (l *LogExporter) Export(ctx context.Context, records []sdklog.Record) error {
	if l.shutdown.Load() {
		return sdklog.ErrExporterShutdown
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	for _, rec := range records {
		if err := ctx.Err(); err != nil {
			return err
		}
		if l.shutdown.Load() {
			return sdklog.ErrExporterShutdown
		}
		attrs := make([]stdslog.Attr, 0, 5)
		if tid := rec.TraceID(); tid.IsValid() {
			attrs = append(attrs, stdslog.String(traceIDKey, tid.String()))
		}
		if sid := rec.SpanID(); sid.IsValid() {
			attrs = append(attrs, stdslog.String(spanIDKey, sid.String()))
		}
		if scope := rec.InstrumentationScope().Name; scope != "" {
			attrs = append(attrs, stdslog.String(scopeKey, scope))
		}
		if eventName := rec.EventName(); eventName != "" {
			attrs = append(attrs, stdslog.String(eventNameKey, eventName))
		}
		attributes := make([]stdslog.Attr, 0, rec.AttributesLen())
		rec.WalkAttributes(func(kv attribute.KeyValue) bool {
			attributes = append(attributes, attributeToSlog(kv))
			return true
		})
		attrs = append(attrs, stdslog.GroupAttrs(attributesKey, attributes...))
		l.logger.LogAttrs(ctx, severityToLevel(rec.Severity()), rec.Body().String(), attrs...)
	}
	return nil
}

func (l *LogExporter) ForceFlush(ctx context.Context) error {
	if l.shutdown.Load() {
		return nil
	}
	return ctx.Err()
}

func (l *LogExporter) Shutdown(ctx context.Context) error {
	if l.shutdown.Load() {
		return nil
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	l.shutdown.Store(true)
	return nil
}

func severityToLevel(s otellog.Severity) stdslog.Level {
	switch {
	case s >= otellog.SeverityError:
		return stdslog.LevelError
	case s >= otellog.SeverityWarn:
		return stdslog.LevelWarn
	case s >= otellog.SeverityInfo:
		return stdslog.LevelInfo
	default:
		return stdslog.LevelDebug
	}
}
