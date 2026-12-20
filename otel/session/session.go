package session

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"

	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/metric"
	semconv "go.opentelemetry.io/otel/semconv/v1.41.0"
	"go.opentelemetry.io/otel/trace"

	"github.com/samber/lo"

	"github.com/Tangerg/scope/core/chat"
	"github.com/Tangerg/scope/otel/errortelemetry"
	"github.com/Tangerg/scope/otel/internal/instrument"
	coresession "github.com/Tangerg/scope/session"
)

const (
	instrumentationName          = "github.com/Tangerg/scope/otel/session"
	operationAttributeName       = "chat_history.operation.name"
	messageCountAttribute        = "chat_history.message.count"
	conversationCountAttribute   = "chat_history.conversation.count"
	operationDurationMetric      = "chat_history.operation.duration"
	operationDurationUnit        = "s"
	operationDurationDescription = "Conversation history operation duration."
)

type historyOperation string

const (
	operationRead         historyOperation = "read"
	operationAppend       historyOperation = "append"
	operationClear        historyOperation = "clear"
	operationList         historyOperation = "list"
	operationView         historyOperation = "view"
	operationRange        historyOperation = "read_range"
	operationCompact      historyOperation = "compact"
	operationBeginTurn    historyOperation = "begin_turn"
	operationLoadTurn     historyOperation = "load_turn"
	operationCompleteTurn historyOperation = "complete_turn"
	operationRecall       historyOperation = "recall"
)

func (h historyOperation) spanName() string { return "session." + string(h) }

var (
	ErrInvalidConfig = errors.New("otel/session: invalid config")
)

type MiddlewareConfig struct {
	System         string
	TracerProvider trace.TracerProvider
	MeterProvider  metric.MeterProvider
}

func (m MiddlewareConfig) Validate() error {
	if strings.TrimSpace(m.System) == "" {
		return fmt.Errorf("%w: system is required", ErrInvalidConfig)
	}
	return nil
}

// Middleware instruments history capabilities without entering a
// provider package or changing the wrapped operation's result.
type Middleware struct {
	system   string
	tracer   trace.Tracer
	duration metric.Float64Histogram
}

func NewMiddleware(config MiddlewareConfig) (Middleware, error) {
	if err := config.Validate(); err != nil {
		return Middleware{}, err
	}
	system := instrument.Dimension(config.System)
	tracerProvider := instrument.TracerProvider(config.TracerProvider)
	meterProvider := instrument.MeterProvider(config.MeterProvider)
	duration, err := meterProvider.Meter(instrumentationName).Float64Histogram(
		operationDurationMetric,
		metric.WithDescription(operationDurationDescription),
		metric.WithUnit(operationDurationUnit),
	)
	if err != nil {
		return Middleware{}, fmt.Errorf("%w: create duration histogram: %w", ErrInvalidConfig, err)
	}
	return Middleware{
		system: system,
		tracer: tracerProvider.Tracer(
			instrumentationName,
			trace.WithSchemaURL(semconv.SchemaURL),
		),
		duration: duration,
	}, nil
}

func (m Middleware) Store(next coresession.Store) coresession.Store {
	if lo.IsNil(next) {
		return nil
	}
	if err := m.validate(); err != nil {
		return invalidHistoryStore{err: err}
	}
	return historyStore{middleware: m, next: next}
}

// Conversations instruments the optional cross-conversation listing
// capability without synthesizing it for stores that do not provide it.
func (m Middleware) Conversations(next coresession.Lister) coresession.Lister {
	if lo.IsNil(next) {
		return nil
	}
	if err := m.validate(); err != nil {
		return invalidHistoryLister{err: err}
	}
	return historyLister{middleware: m, next: next}
}

func (m Middleware) Context(next coresession.ContextStore) coresession.ContextStore {
	if lo.IsNil(next) {
		return nil
	}
	return contextStore{middleware: m, next: next}
}

func (m Middleware) Range(next coresession.RangeReader) coresession.RangeReader {
	if lo.IsNil(next) {
		return nil
	}
	return rangeReader{middleware: m, next: next}
}

func (m Middleware) Recall(next RecallSearcher) RecallSearcher {
	if lo.IsNil(next) {
		return nil
	}
	return recallSearcher{middleware: m, next: next}
}

func (m Middleware) Turns(next coresession.TurnStore) coresession.TurnStore {
	if lo.IsNil(next) {
		return nil
	}
	return turnStore{middleware: m, next: next}
}

func (m Middleware) validate() error {
	if lo.IsNil(m.tracer) || lo.IsNil(m.duration) {
		return fmt.Errorf("%w: middleware must be constructed with NewMiddleware", ErrInvalidConfig)
	}
	return nil
}

func (m Middleware) start(
	ctx context.Context,
	operation historyOperation,
	conversationID coresession.ConversationID,
	extra ...attribute.KeyValue,
) (context.Context, historyObservation) {
	metricAttributes := []attribute.KeyValue{
		semconv.DBSystemNameKey.String(m.system),
		attribute.String(operationAttributeName, string(operation)),
	}
	attrs := slices.Clone(metricAttributes)
	if conversationID != "" {
		attrs = append(attrs, semconv.GenAIConversationID(conversationID.String()))
	}
	attrs = append(attrs, extra...)
	spanCtx, measurement := instrument.StartMeasurement(ctx, m.tracer, operation.spanName(), trace.SpanKindClient, attrs...)
	return spanCtx, historyObservation{ctx: spanCtx, duration: m.duration, measurement: measurement, metricAttributes: metricAttributes}
}

type historyObservation struct {
	ctx              context.Context
	duration         metric.Float64Histogram
	measurement      instrument.Measurement
	metricAttributes []attribute.KeyValue
}

func (h historyObservation) finish(err error) {
	h.measurement.End(h.ctx, h.duration, errortelemetry.Classify(err,
		errortelemetry.Class{Err: coresession.ErrContextConflict, Type: "session.context_conflict"},
		errortelemetry.Class{Err: coresession.ErrTurnInProgress, Type: "session.turn_in_progress"},
		errortelemetry.Class{Err: coresession.ErrTurnConflict, Type: "session.turn_conflict"},
		errortelemetry.Class{Err: coresession.ErrConversationClosed, Type: "session.closed"},
	), h.metricAttributes...)
}

type historyStore struct {
	middleware Middleware
	next       coresession.Store
}

type invalidHistoryStore struct{ err error }

func (i invalidHistoryStore) Read(context.Context, coresession.ConversationID) ([]chat.Message, error) {
	return nil, i.err
}

func (i invalidHistoryStore) Append(context.Context, coresession.Batch) (coresession.Receipt, error) {
	return coresession.Receipt{}, i.err
}

func (i invalidHistoryStore) Clear(context.Context, coresession.ConversationID) error {
	return i.err
}

func (h historyStore) Read(ctx context.Context, conversationID coresession.ConversationID) (messages []chat.Message, err error) {
	ctx, observation := h.middleware.start(ctx, operationRead, conversationID)
	defer errortelemetry.Finish(&err, observation.finish)
	messages, err = h.next.Read(ctx, conversationID)
	observation.measurement.SetAttributes(attribute.Int(messageCountAttribute, len(messages)))
	return messages, err
}

func (h historyStore) Append(ctx context.Context, batch coresession.Batch) (receipt coresession.Receipt, err error) {
	ctx, observation := h.middleware.start(ctx, operationAppend, batch.Receipt().ConversationID,
		attribute.Int(messageCountAttribute, batch.Transcript().Len()),
	)
	defer errortelemetry.Finish(&err, observation.finish)
	return h.next.Append(ctx, batch)
}

func (h historyStore) Clear(ctx context.Context, conversationID coresession.ConversationID) (err error) {
	ctx, observation := h.middleware.start(ctx, operationClear, conversationID)
	defer errortelemetry.Finish(&err, observation.finish)
	return h.next.Clear(ctx, conversationID)
}

type historyLister struct {
	middleware Middleware
	next       coresession.Lister
}

type invalidHistoryLister struct{ err error }

func (i invalidHistoryLister) Conversations(context.Context) ([]coresession.ConversationID, error) {
	return nil, i.err
}

func (h historyLister) Conversations(ctx context.Context) (ids []coresession.ConversationID, err error) {
	ctx, observation := h.middleware.start(ctx, operationList, "")
	defer errortelemetry.Finish(&err, observation.finish)
	ids, err = h.next.Conversations(ctx)
	observation.measurement.SetAttributes(attribute.Int(conversationCountAttribute, len(ids)))
	return ids, err
}
