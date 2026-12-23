package instrument

import (
	"strings"

	"github.com/samber/lo"
	apiotel "go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/log"
	"go.opentelemetry.io/otel/metric"
	"go.opentelemetry.io/otel/trace"
)

// InputCountKey counts the inputs of one batched GenAI request, which the
// semantic conventions do not yet name.
const InputCountKey = attribute.Key("gen_ai.request.input.count")

func TracerProvider(provider trace.TracerProvider) trace.TracerProvider {
	if lo.IsNil(provider) {
		return apiotel.GetTracerProvider()
	}
	return provider
}

func MeterProvider(provider metric.MeterProvider) metric.MeterProvider {
	if lo.IsNil(provider) {
		return apiotel.GetMeterProvider()
	}
	return provider
}

func LoggerProvider(provider log.LoggerProvider) log.LoggerProvider {
	if lo.IsNil(provider) {
		return apiotel.GetLoggerProvider()
	}
	return provider
}

func Dimension(value string) string {
	return strings.ToLower(strings.TrimSpace(value))
}
