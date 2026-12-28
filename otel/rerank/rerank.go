// Package rerank instruments reranking models by the rules of
// [github.com/Tangerg/scope/otel].
package rerank

import (
	"context"
	"errors"
	"fmt"

	"github.com/samber/lo"
	"go.opentelemetry.io/otel/attribute"
	otellog "go.opentelemetry.io/otel/log"
	"go.opentelemetry.io/otel/metric"
	"go.opentelemetry.io/otel/semconv/v1.41.0/genaiconv"
	"go.opentelemetry.io/otel/trace"

	"github.com/Tangerg/scope/core/rerank"
	"github.com/Tangerg/scope/otel/errortelemetry"
	"github.com/Tangerg/scope/otel/internal/genaimetric"
	"github.com/Tangerg/scope/otel/internal/instrument"
)

const (
	instrumentationName                                  = "github.com/Tangerg/scope/otel/rerank"
	operationName            genaiconv.OperationNameAttr = "rerank"
	documentCountKey                                     = attribute.Key("gen_ai.request.document.count")
	errorTypeInvalidRequest                              = "rerank.invalid_request"
	errorTypeInvalidOptions                              = "rerank.invalid_options"
	errorTypeInvalidResponse                             = "rerank.invalid_response"
)

var (
	ErrInvalidConfig = errors.New("otel/rerank: invalid config")
)

type MiddlewareConfig struct {
	Provider       string
	TracerProvider trace.TracerProvider
	MeterProvider  metric.MeterProvider
	LoggerProvider otellog.LoggerProvider
}

type Middleware struct {
	client instrument.Client
	tokens genaiconv.ClientTokenUsage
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
	tokens, err := genaiconv.NewClientTokenUsage(client.Meter, genaimetric.TokenBuckets())
	if err != nil {
		return Middleware{}, fmt.Errorf("%w: create token histogram: %w", ErrInvalidConfig, err)
	}
	return Middleware{client: client, tokens: tokens}, nil
}

func (m Middleware) Call(next rerank.Model) rerank.Model {
	if lo.IsNil(next) {
		return nil
	}
	if !m.client.Ready() || lo.IsNil(m.tokens.Inst()) {
		err := fmt.Errorf("%w: middleware must be constructed with NewMiddleware", ErrInvalidConfig)
		return rerank.ModelFunc(func(context.Context, *rerank.Request) (*rerank.Response, error) { return nil, err })
	}
	return rerank.ModelFunc(func(ctx context.Context, request *rerank.Request) (response *rerank.Response, err error) {
		spanCtx, operation := m.client.StartOperation(ctx, operationName, requestModel(request), requestAttributes(request)...)
		defer errortelemetry.Finish(&err, func(observedError error) {
			m.finish(spanCtx, operation, response, observedError)
		})
		response, err = next.Call(spanCtx, request)
		return response, err
	})
}

func requestModel(request *rerank.Request) string {
	if request == nil {
		return ""
	}
	return request.Options.Model
}

func requestAttributes(request *rerank.Request) []attribute.KeyValue {
	if request == nil {
		return nil
	}
	return []attribute.KeyValue{documentCountKey.Int(len(request.Documents))}
}

func (m Middleware) finish(ctx context.Context, operation *instrument.Operation, response *rerank.Response, err error) {
	if response != nil && response.Metadata != nil {
		operation.ObserveResponseModel(response.Metadata.Model)
		if usage := response.Metadata.Usage; usage != nil {
			operation.ObserveUsage(ctx, m.tokens, usage.InputTokens, nil)
		}
	}
	operation.End(ctx, err)
}

func errorTypeAttribute(err error) attribute.KeyValue {
	return errortelemetry.Classify(err,
		errortelemetry.Class{Err: rerank.ErrInvalidRequest, Type: errorTypeInvalidRequest},
		errortelemetry.Class{Err: rerank.ErrInvalidOptions, Type: errorTypeInvalidOptions},
		errortelemetry.Class{Err: rerank.ErrInvalidResponse, Type: errorTypeInvalidResponse},
	)
}
