package otel_test

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/codes"
	"go.opentelemetry.io/otel/sdk/metric/metricdata"

	"github.com/Tangerg/scope/core/tool"
	"github.com/Tangerg/scope/core/vectorstore"
	"github.com/Tangerg/scope/core/vectorstore/filter"
	"github.com/Tangerg/scope/jsonschema"
	"github.com/Tangerg/scope/otel/internal/spantest"
	oteltool "github.com/Tangerg/scope/otel/tool"
	otelvectorstore "github.com/Tangerg/scope/otel/vectorstore"
)

func TestCapabilityPanicsEndObservationAndPropagateUnchanged(t *testing.T) {
	for _, operation := range []string{"tool", "index", "search", "delete_ids", "delete_where"} {
		t.Run(operation, func(t *testing.T) {
			telemetry := newCallTelemetry(t)
			value := &struct{ Secret string }{Secret: "private-panic-payload"}
			capability := panickingCapability{value: value}
			var recovered any
			func() {
				defer func() { recovered = recover() }()
				capability.invoke(t, operation, telemetry)
			}()
			if recovered != value {
				t.Fatalf("panic = %v, want original pointer", recovered)
			}
			span := spantest.Only(t, telemetry.spans)
			attributes := attribute.NewSet(span.Attributes()...)
			classification, _ := attributes.Value("error.type")
			if classification.AsString() != "panic" || span.Status().Code != codes.Error || span.Status().Description != "panic" {
				t.Fatalf("classification/status = %v/%v", classification, span.Status())
			}
			if len(span.Events()) != 1 {
				t.Fatalf("exception events = %d, want 1", len(span.Events()))
			}
			for _, entry := range append(span.Attributes(), span.Events()[0].Attributes...) {
				if strings.Contains(entry.Value.String(), value.Secret) || entry.Key == "exception.message" {
					t.Fatalf("panic value leaked into %s", entry.Key)
				}
			}
			var count uint64
			for _, scope := range telemetry.metrics(t).ScopeMetrics {
				for _, observed := range scope.Metrics {
					if !strings.HasSuffix(observed.Name, ".duration") {
						continue
					}
					for _, point := range observed.Data.(metricdata.Histogram[float64]).DataPoints {
						count += point.Count
						classification, _ := point.Attributes.Value("error.type")
						if classification.AsString() != "panic" {
							t.Fatalf("duration error.type = %q", classification.AsString())
						}
					}
				}
			}
			if count != 1 {
				t.Fatalf("duration records = %d, want 1", count)
			}
		})
	}
}

type panickingCapability struct{ value any }

func (p panickingCapability) Definition() tool.Definition {
	return tool.Definition{Name: "panic", InputSchema: jsonschema.MustParse(json.RawMessage(`{"type":"object"}`))}
}

func (p panickingCapability) Call(context.Context, tool.Invocation) (tool.Result, error) {
	panic(p.value)
}

func (p panickingCapability) Upsert(context.Context, *vectorstore.Batch) error { panic(p.value) }

func (p panickingCapability) Query(context.Context, *vectorstore.Query) (*vectorstore.SearchResponse, error) {
	panic(p.value)
}

func (p panickingCapability) DeleteIDs(context.Context, []string) error { panic(p.value) }

func (p panickingCapability) DeleteWhere(context.Context, filter.Predicate) error { panic(p.value) }

func (p panickingCapability) invoke(t *testing.T, operation string, telemetry *callTelemetry) {
	t.Helper()
	switch operation {
	case "tool":
		middleware, err := oteltool.NewMiddleware(oteltool.MiddlewareConfig{TracerProvider: telemetry.traces, MeterProvider: telemetry.meters})
		if err != nil {
			t.Fatal(err)
		}
		wrapped := middleware.Call(p)
		_, _ = wrapped.Call(t.Context(), tool.Invocation{})
	case "index", "search", "delete_ids", "delete_where":
		middleware, err := otelvectorstore.NewMiddleware(otelvectorstore.MiddlewareConfig{System: "memory", TracerProvider: telemetry.traces, MeterProvider: telemetry.meters})
		if err != nil {
			t.Fatal(err)
		}
		switch operation {
		case "index":
			_ = middleware.Upsert(p).Upsert(t.Context(), nil)
		case "search":
			_, _ = middleware.Query(p).Query(t.Context(), nil)
		case "delete_ids":
			_ = middleware.DeleteIDs(p).DeleteIDs(t.Context(), nil)
		case "delete_where":
			_ = middleware.DeleteWhere(p).DeleteWhere(t.Context(), filter.Predicate{})
		}
	default:
		t.Fatalf("unknown operation %q", operation)
	}
}
