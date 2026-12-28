package rag

import (
	"context"
	"errors"
	"fmt"

	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/metric"
	"go.opentelemetry.io/otel/trace"

	"github.com/samber/lo"

	"github.com/Tangerg/scope/otel/errortelemetry"
	"github.com/Tangerg/scope/otel/internal/instrument"
	"github.com/Tangerg/scope/rag"
)

const (
	instrumentationName          = "github.com/Tangerg/scope/otel/rag"
	retrieveSpanName             = "rag.retrieve"
	operationDurationName        = "rag.operation.duration"
	operationDurationDescription = "RAG operation duration."
	operationDurationUnit        = "s"
	operationAttributeName       = "rag.operation.name"
	documentCountAttribute       = "rag.document.count"
	retrieveOperation            = "retrieve"
)

var (
	ErrInvalidConfig = errors.New("otel/rag: invalid config")
)

type MiddlewareConfig struct {
	TracerProvider trace.TracerProvider
	MeterProvider  metric.MeterProvider
}

type Middleware struct {
	tracer   trace.Tracer
	duration metric.Float64Histogram
}

func NewMiddleware(config MiddlewareConfig) (Middleware, error) {
	tracerProvider := instrument.TracerProvider(config.TracerProvider)
	meterProvider := instrument.MeterProvider(config.MeterProvider)
	duration, err := meterProvider.Meter(instrumentationName).Float64Histogram(
		operationDurationName,
		metric.WithDescription(operationDurationDescription),
		metric.WithUnit(operationDurationUnit),
	)
	if err != nil {
		return Middleware{}, fmt.Errorf("%w: create duration histogram: %w", ErrInvalidConfig, err)
	}
	return Middleware{
		tracer: tracerProvider.Tracer(instrumentationName), duration: duration,
	}, nil
}

func (m Middleware) Retrieve(next rag.Retriever) rag.Retriever {
	if lo.IsNil(next) {
		return nil
	}
	if lo.IsNil(m.tracer) || lo.IsNil(m.duration) {
		err := fmt.Errorf("%w: middleware must be constructed with NewMiddleware", ErrInvalidConfig)
		return rag.RetrieverFunc(func(context.Context, rag.Query) (rag.Candidates, error) { return nil, err })
	}
	return &instrumentedRetriever{middleware: m, next: next}
}

type instrumentedRetriever struct {
	middleware Middleware
	next       rag.Retriever
}

func (i *instrumentedRetriever) Retrieve(
	ctx context.Context,
	query rag.Query,
) (candidates rag.Candidates, err error) {
	metricAttributes := []attribute.KeyValue{
		attribute.String(operationAttributeName, retrieveOperation),
	}
	ctx, measurement := instrument.StartMeasurement(ctx, i.middleware.tracer, retrieveSpanName, trace.SpanKindInternal, metricAttributes...)
	defer errortelemetry.Finish(&err, func(observedError error) {
		measurement.End(ctx, i.middleware.duration, errortelemetry.Classify(observedError), metricAttributes...)
	})
	candidates, err = i.next.Retrieve(ctx, query)
	measurement.SetAttributes(attribute.Int(documentCountAttribute, len(candidates)))
	return candidates, err
}

var _ rag.Retriever = (*instrumentedRetriever)(nil)
