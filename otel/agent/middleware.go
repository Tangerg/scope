package agent

import (
	"context"
	"errors"
	"fmt"

	"github.com/samber/lo"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/metric"
	"go.opentelemetry.io/otel/trace"

	"github.com/Tangerg/scope/agent/interaction"
	"github.com/Tangerg/scope/agent/run"
	"github.com/Tangerg/scope/otel/internal/instrument"
)

// MiddlewareConfig configures the instrumentation of a Runtime's physical
// I/O. Nil providers use the corresponding OpenTelemetry globals.
type MiddlewareConfig struct {
	TracerProvider trace.TracerProvider
	MeterProvider  metric.MeterProvider
}

// Middleware instruments the physical I/O of a Runtime: its Store operations
// and every dispatch. The Observer separately projects the committed log. It
// is immutable after construction and safe for concurrent use.
type Middleware struct {
	tracer               trace.Tracer
	logOperationDuration metric.Float64Histogram
	logBatchBytes        metric.Int64Histogram
	searchDuration       metric.Float64Histogram
}

func NewMiddleware(config MiddlewareConfig) (Middleware, error) {
	meter := instrument.MeterProvider(config.MeterProvider).Meter(instrumentationName)
	duration, durationErr := meter.Float64Histogram(logOperationDurationMetricName, metric.WithUnit(durationUnit))
	bytes, bytesErr := meter.Int64Histogram(logBatchBytesMetricName, metric.WithUnit(byteUnit))
	search, searchErr := meter.Float64Histogram("scope.discovery.search.duration", metric.WithUnit(durationUnit))
	if err := errors.Join(durationErr, bytesErr, searchErr); err != nil {
		return Middleware{}, fmt.Errorf("%w: %w", ErrInvalidConfig, err)
	}
	return Middleware{
		tracer:               instrument.TracerProvider(config.TracerProvider).Tracer(instrumentationName),
		logOperationDuration: duration,
		logBatchBytes:        bytes,
		searchDuration:       search,
	}, nil
}

// Store decorates a run.Store for Config.Store. Append, Load and Read pass
// through exactly while their duration and the total proposed record body bytes are
// measured; a failed acknowledgment is never classified as rollback.
func (m Middleware) Store(next run.Store) run.Store {
	if lo.IsNil(next) {
		return nil
	}
	return &observedStore{middleware: m, next: next}
}

// Dispatch is a run.DispatchMiddleware. It spans each physical dispatch and
// propagates the span to downstream SDK calls. A dispatch repeated under the
// same EffectID produces another span.
func (m Middleware) Dispatch(next run.Dispatcher) run.Dispatcher {
	if lo.IsNil(next) {
		return nil
	}
	return &observedDispatcher{middleware: m, next: next}
}

// ToolSearch measures portable and native client search without recording
// query text or tool names.
func (m Middleware) ToolSearch(next interaction.ToolSearcher) interaction.ToolSearcher {
	if lo.IsNil(next) {
		return nil
	}
	return observedSearch{middleware: m, next: next}
}

func (m Middleware) start(ctx context.Context, name string, attributes ...attribute.KeyValue) (context.Context, instrument.Measurement, error) {
	if err := m.validate(); err != nil {
		return ctx, instrument.Measurement{}, err
	}
	ctx, measurement := instrument.StartMeasurement(ctx, m.tracer, name, trace.SpanKindInternal, attributes...)
	return ctx, measurement, nil
}

func (m Middleware) validate() error {
	if lo.IsNil(m.tracer) || lo.IsNil(m.logOperationDuration) || lo.IsNil(m.logBatchBytes) || lo.IsNil(m.searchDuration) {
		return fmt.Errorf("%w: middleware must be constructed with NewMiddleware", ErrInvalidConfig)
	}
	return nil
}
