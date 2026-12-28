// Package image instruments image models by the rules of
// [github.com/Tangerg/scope/otel].
package image

import (
	"context"
	"errors"
	"fmt"

	"github.com/samber/lo"
	"go.opentelemetry.io/otel/attribute"
	otellog "go.opentelemetry.io/otel/log"
	"go.opentelemetry.io/otel/metric"
	semconv "go.opentelemetry.io/otel/semconv/v1.41.0"
	"go.opentelemetry.io/otel/semconv/v1.41.0/genaiconv"
	"go.opentelemetry.io/otel/trace"

	"github.com/Tangerg/scope/core/image"
	"github.com/Tangerg/scope/otel/errortelemetry"
	"github.com/Tangerg/scope/otel/internal/instrument"
)

const (
	instrumentationName      = "github.com/Tangerg/scope/otel/image"
	errorTypeInvalidRequest  = "image.invalid_request"
	errorTypeInvalidOptions  = "image.invalid_options"
	errorTypeInvalidResponse = "image.invalid_response"
)

var (
	ErrInvalidConfig = errors.New("otel/image: invalid config")
)

type MiddlewareConfig struct {
	Provider       string
	TracerProvider trace.TracerProvider
	MeterProvider  metric.MeterProvider
	LoggerProvider otellog.LoggerProvider
}

type Middleware struct {
	client instrument.Client
}

func NewMiddleware(config MiddlewareConfig) (Middleware, error) {
	client, err := instrument.NewClient(instrument.ClientConfig{
		InstrumentationName: instrumentationName, Provider: config.Provider,
		TracerProvider: config.TracerProvider, MeterProvider: config.MeterProvider, LoggerProvider: config.LoggerProvider,
		ClassifyError: errorTypeAttribute,
	})
	if err != nil {
		return Middleware{}, fmt.Errorf("%w: %w", ErrInvalidConfig, err)
	}
	return Middleware{client: client}, nil
}

func (m Middleware) Call(next image.Model) image.Model {
	if lo.IsNil(next) {
		return nil
	}
	if !m.client.Ready() {
		err := fmt.Errorf("%w: middleware must be constructed with NewMiddleware", ErrInvalidConfig)
		return image.ModelFunc(func(context.Context, *image.Request) (*image.Response, error) { return nil, err })
	}
	return image.ModelFunc(func(ctx context.Context, request *image.Request) (response *image.Response, err error) {
		spanCtx, operation := m.client.StartOperation(ctx, genaiconv.OperationNameGenerateContent, requestModel(request), semconv.GenAIOutputTypeImage)
		defer errortelemetry.Finish(&err, func(observedError error) { operation.End(spanCtx, observedError) })
		return next.Call(spanCtx, request)
	})
}

func requestModel(request *image.Request) string {
	if request == nil {
		return ""
	}
	return request.Options.Model
}

func errorTypeAttribute(err error) attribute.KeyValue {
	return errortelemetry.Classify(err,
		errortelemetry.Class{Err: image.ErrInvalidRequest, Type: errorTypeInvalidRequest},
		errortelemetry.Class{Err: image.ErrInvalidOptions, Type: errorTypeInvalidOptions},
		errortelemetry.Class{Err: image.ErrInvalidResponse, Type: errorTypeInvalidResponse},
	)
}
