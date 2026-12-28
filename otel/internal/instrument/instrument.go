package instrument

import (
	"strings"

	"github.com/samber/lo"
	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/attribute"
	otellog "go.opentelemetry.io/otel/log"
	"go.opentelemetry.io/otel/metric"
	"go.opentelemetry.io/otel/trace"
)

// InputCountKey counts the inputs of a request, for which the GenAI semantic
// conventions have no attribute.
const InputCountKey = attribute.Key("gen_ai.request.input.count")

func TracerProvider(provider trace.TracerProvider) trace.TracerProvider {
	if lo.IsNil(provider) {
		return otel.GetTracerProvider()
	}
	return provider
}

func MeterProvider(provider metric.MeterProvider) metric.MeterProvider {
	if lo.IsNil(provider) {
		return otel.GetMeterProvider()
	}
	return provider
}

func LoggerProvider(provider otellog.LoggerProvider) otellog.LoggerProvider {
	if lo.IsNil(provider) {
		return otel.GetLoggerProvider()
	}
	return provider
}

func Dimension(value string) string {
	return strings.ToLower(strings.TrimSpace(value))
}
