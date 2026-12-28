// Package speech instruments speech models by the rules of
// [github.com/Tangerg/scope/otel].
package speech

import (
	"context"
	"errors"
	"fmt"
	"iter"
	"time"

	"github.com/samber/lo"
	"go.opentelemetry.io/otel/attribute"
	otellog "go.opentelemetry.io/otel/log"
	"go.opentelemetry.io/otel/metric"
	semconv "go.opentelemetry.io/otel/semconv/v1.41.0"
	"go.opentelemetry.io/otel/semconv/v1.41.0/genaiconv"
	"go.opentelemetry.io/otel/trace"

	"github.com/Tangerg/scope/core/speech"
	"github.com/Tangerg/scope/otel/errortelemetry"
	"github.com/Tangerg/scope/otel/internal/instrument"
)

const (
	instrumentationName                                  = "github.com/Tangerg/scope/otel/speech"
	operationName            genaiconv.OperationNameAttr = "synthesize_speech"
	errorTypeInvalidRequest                              = "speech.invalid_request"
	errorTypeInvalidOptions                              = "speech.invalid_options"
	errorTypeInvalidResponse                             = "speech.invalid_response"
	errorTypeInvalidStreamer                             = "otel.speech.invalid_streamer"
)

var (
	ErrInvalidConfig   = errors.New("otel/speech: invalid config")
	ErrInvalidStreamer = errors.New("otel/speech: invalid streamer")
)

type MiddlewareConfig struct {
	Provider       string
	TracerProvider trace.TracerProvider
	MeterProvider  metric.MeterProvider
	LoggerProvider otellog.LoggerProvider
}

type Middleware struct {
	client instrument.Client
	timing instrument.ChunkTiming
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
	timing, err := instrument.NewChunkTiming(client.Meter)
	if err != nil {
		return Middleware{}, fmt.Errorf("%w: %w", ErrInvalidConfig, err)
	}
	return Middleware{client: client, timing: timing}, nil
}

func (m Middleware) Call(next speech.Model) speech.Model {
	if lo.IsNil(next) {
		return nil
	}
	if err := m.validate(); err != nil {
		return speech.ModelFunc(func(context.Context, *speech.Request) (*speech.Response, error) { return nil, err })
	}
	return speech.ModelFunc(func(ctx context.Context, request *speech.Request) (response *speech.Response, err error) {
		ctx, operation := m.start(ctx, request, false)
		defer errortelemetry.Finish(&err, func(observedError error) { operation.End(ctx, observedError) })
		response, err = next.Call(ctx, request)
		observeResponseModel(operation, response)
		return response, err
	})
}

func (m Middleware) Stream(next speech.Streamer) speech.Streamer {
	if lo.IsNil(next) {
		return nil
	}
	if err := m.validate(); err != nil {
		return speech.StreamerFunc(func(context.Context, *speech.Request) iter.Seq2[*speech.Response, error] {
			return func(yield func(*speech.Response, error) bool) { yield(nil, err) }
		})
	}
	return speech.StreamerFunc(func(ctx context.Context, request *speech.Request) iter.Seq2[*speech.Response, error] {
		return func(yield func(*speech.Response, error) bool) {
			spanCtx, operation := m.start(ctx, request, true)
			var streamErr error
			defer errortelemetry.Finish(&streamErr, func(observedError error) { operation.End(spanCtx, observedError) })
			sequence := next.Stream(spanCtx, request)
			if sequence == nil {
				streamErr = fmt.Errorf("%w: nil stream sequence", ErrInvalidStreamer)
				yield(nil, streamErr)
				return
			}
			for response, err := range sequence {
				if response != nil {
					receivedAt := time.Now()
					observeResponseModel(operation, response)
					operation.ObserveChunk(spanCtx, m.timing, receivedAt)
				}
				streamErr = err
				keepGoing := yield(response, err)
				if err != nil || !keepGoing {
					return
				}
			}
		}
	})
}

func (m Middleware) validate() error {
	if !m.client.Ready() || !m.timing.Ready() {
		return fmt.Errorf("%w: middleware must be constructed with NewMiddleware", ErrInvalidConfig)
	}
	return nil
}

func (m Middleware) start(ctx context.Context, request *speech.Request, streaming bool) (context.Context, *instrument.Operation) {
	model := ""
	if request != nil {
		model = request.Options.Model
	}
	return m.client.StartOperation(ctx, operationName, model, semconv.GenAIOutputTypeSpeech, semconv.GenAIRequestStreamKey.Bool(streaming))
}

func observeResponseModel(operation *instrument.Operation, response *speech.Response) {
	if response != nil && response.Metadata != nil {
		operation.ObserveResponseModel(response.Metadata.Model)
	}
}

func errorTypeAttribute(err error) attribute.KeyValue {
	return errortelemetry.Classify(err,
		errortelemetry.Class{Err: speech.ErrInvalidRequest, Type: errorTypeInvalidRequest},
		errortelemetry.Class{Err: speech.ErrInvalidOptions, Type: errorTypeInvalidOptions},
		errortelemetry.Class{Err: speech.ErrInvalidResponse, Type: errorTypeInvalidResponse},
		errortelemetry.Class{Err: ErrInvalidStreamer, Type: errorTypeInvalidStreamer},
	)
}
