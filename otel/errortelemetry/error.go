// Package errortelemetry records errors without their text.
package errortelemetry

import (
	"context"
	"errors"
	"time"

	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/codes"
	otellog "go.opentelemetry.io/otel/log"
	semconv "go.opentelemetry.io/otel/semconv/v1.41.0"
	"go.opentelemetry.io/otel/trace"
)

const (
	exceptionEvent           = "exception"
	genAIExceptionEvent      = "gen_ai.client.operation.exception"
	panicClassification      = "panic"
	canceledClassification   = "context.canceled"
	deadlineClassification   = "context.deadline_exceeded"
	exceptionSeverityWarning = "WARN"
)

// Class gives errors that match Err the error.type Type.
type Class struct {
	Err  error
	Type string
}

// Classify returns the error.type attribute of err. A canceled or expired
// context comes before the classes, and [semconv.ErrorType] after them. The
// attribute of a nil error is not Valid.
func Classify(err error, classes ...Class) attribute.KeyValue {
	switch {
	case err == nil:
		return attribute.KeyValue{}
	case errors.Is(err, context.Canceled):
		return semconv.ErrorTypeKey.String(canceledClassification)
	case errors.Is(err, context.DeadlineExceeded):
		return semconv.ErrorTypeKey.String(deadlineClassification)
	}
	for _, class := range classes {
		if errors.Is(err, class.Err) {
			return semconv.ErrorTypeKey.String(class.Type)
		}
	}
	return semconv.ErrorType(err)
}

type panicError struct{}

func (panicError) Error() string { return panicClassification }

func (panicError) ErrorType() string { return panicClassification }

// Finish calls record with the error in err. During a panic it passes an error
// of the type panic instead, without the value of the panic, which goes on.
// Defer it directly, because it recovers.
func Finish(err *error, record func(error)) {
	panicked := recover()
	observedError := *err
	if panicked != nil {
		observedError = panicError{}
	}
	record(observedError)
	if panicked != nil {
		panic(panicked)
	}
}

// Record marks span as failed. classification must not have the text of an
// error.
func Record(span trace.Span, classification attribute.KeyValue, options ...trace.EventOption) {
	span.SetAttributes(classification)
	span.SetStatus(codes.Error, classification.Value.AsString())
	options = append(options, trace.WithAttributes(semconv.ExceptionType(classification.Value.AsString())))
	span.AddEvent(exceptionEvent, options...)
}

// EmitGenAIException emits the event gen_ai.client.operation.exception without
// the text of the error, even if ctx is canceled.
func EmitGenAIException(ctx context.Context, logger otellog.Logger, classification attribute.KeyValue, occurredAt time.Time) {
	var record otellog.Record
	record.SetEventName(genAIExceptionEvent)
	record.SetTimestamp(occurredAt)
	record.SetSeverity(otellog.SeverityWarn)
	record.SetSeverityText(exceptionSeverityWarning)
	record.AddAttributes(semconv.ExceptionType(classification.Value.AsString()))
	logger.Emit(context.WithoutCancel(ctx), record)
}
