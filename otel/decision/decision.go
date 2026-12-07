// Package decision instruments Core decision calls with OpenTelemetry.
package decision

import (
	"context"
	"errors"
	"fmt"

	"github.com/samber/lo"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/log"
	"go.opentelemetry.io/otel/metric"
	"go.opentelemetry.io/otel/semconv/v1.41.0/genaiconv"
	"go.opentelemetry.io/otel/trace"

	coredecision "github.com/Tangerg/scope/core/decision"
	"github.com/Tangerg/scope/core/invocation"
	"github.com/Tangerg/scope/otel/errortelemetry"
	"github.com/Tangerg/scope/otel/internal/genaimetric"
	"github.com/Tangerg/scope/otel/internal/instrument"
)

var ErrInvalidConfig = errors.New("otel/decision: invalid config")

const operationName genaiconv.OperationNameAttr = "decision"

type MiddlewareConfig struct {
	Provider       string
	TracerProvider trace.TracerProvider
	MeterProvider  metric.MeterProvider
	LoggerProvider log.LoggerProvider
}

type Middleware struct {
	client instrument.Client
	tokens genaiconv.ClientTokenUsage
}

func NewMiddleware(config MiddlewareConfig) (Middleware, error) {
	client, err := instrument.NewClient(instrument.ClientConfig{
		InstrumentationName: "github.com/Tangerg/scope/otel/decision", Provider: config.Provider,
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

func (m Middleware) Call(next coredecision.Model) coredecision.Model {
	if lo.IsNil(next) {
		return nil
	}
	if !m.client.Ready() || lo.IsNil(m.tokens.Inst()) {
		err := fmt.Errorf("%w: middleware must be constructed with NewMiddleware", ErrInvalidConfig)
		return coredecision.ModelFunc(func(context.Context, *coredecision.Request) (*coredecision.Response, error) { return nil, err })
	}
	return coredecision.ModelFunc(func(ctx context.Context, request *coredecision.Request) (response *coredecision.Response, err error) {
		var model string
		var attributes []attribute.KeyValue
		if request != nil {
			model = request.Options.Model
			attributes = []attribute.KeyValue{attribute.Int("gen_ai.request.question.count", len(request.Questions))}
		}
		spanCtx, operation := m.client.StartOperation(ctx, operationName, model, attributes...)
		defer errortelemetry.Finish(&err, func(observedError error) {
			m.finish(spanCtx, operation, response, observedError)
		})
		response, err = next.Call(spanCtx, request)
		return response, err
	})
}

func (m Middleware) finish(ctx context.Context, operation *instrument.Operation, response *coredecision.Response, err error) {
	var knownInput, knownOutput bool
	if response != nil {
		refusals := 0
		for _, answer := range response.Answers {
			if answer.Refusal != nil {
				refusals++
			}
		}
		operation.SetAttributes(attribute.Int("gen_ai.response.answer.count", len(response.Answers)), attribute.Int("gen_ai.response.refusal.count", refusals))
		if md := response.Metadata; md != nil {
			operation.ObserveResponseModel(md.Model)
			if usage := md.Usage; usage != nil {
				input := int64(-1)
				if usage.InputTokens != nil {
					knownInput = true
					input = *usage.InputTokens
				}
				knownOutput = usage.OutputTokens != nil
				operation.ObserveUsage(ctx, m.tokens, input, usage.OutputTokens)
			}
		}
	}
	operation.SetAttributes(attribute.Bool("scope.usage.input.known", knownInput), attribute.Bool("scope.usage.output.known", knownOutput))
	if err != nil {
		operation.SetAttributes(attribute.String("scope.invocation.failure_kind", string(invocation.ClassifyFailure(err))))
	}
	operation.End(ctx, err)
}

func errorTypeAttribute(err error) attribute.KeyValue {
	return errortelemetry.Classify(err,
		errortelemetry.Class{Err: coredecision.ErrInvalidRequest, Type: "decision.invalid_request"},
		errortelemetry.Class{Err: coredecision.ErrInvalidOptions, Type: "decision.invalid_options"},
		errortelemetry.Class{Err: coredecision.ErrInvalidResponse, Type: "decision.invalid_response"},
	)
}
