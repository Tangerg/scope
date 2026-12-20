package agent

import (
	"context"

	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/trace"

	"github.com/Tangerg/scope/agent/interaction"
	"github.com/Tangerg/scope/otel/errortelemetry"
	"github.com/Tangerg/scope/otel/internal/instrument"
)

type observedSearch struct {
	middleware Middleware
	next       interaction.ToolSearcher
}

func (o observedSearch) Search(ctx context.Context, query string, directory interaction.ToolDirectory) (hits []string, err error) {
	if validationErr := o.middleware.validate(); validationErr != nil {
		return nil, validationErr
	}
	ctx, measurement := instrument.StartMeasurement(ctx, o.middleware.tracer, "scope.discovery.search", trace.SpanKindInternal,
		attribute.Int("scope.discovery.candidate.count", directory.Len()))
	defer errortelemetry.Finish(&err, func(ended error) {
		if ended == nil {
			trace.SpanFromContext(ctx).SetAttributes(attribute.Int("scope.discovery.loaded.count", len(hits)))
		}
		measurement.End(ctx, o.middleware.searchDuration, errortelemetry.Classify(ended),
			attribute.Bool("scope.discovery.no_matches", ended == nil && len(hits) == 0))
	})
	return o.next.Search(ctx, query, directory)
}
