package chat_test

import (
	"context"
	"testing"

	"github.com/Tangerg/scope/jsonschema"

	"go.opentelemetry.io/otel/attribute"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	"go.opentelemetry.io/otel/sdk/trace/tracetest"

	"github.com/Tangerg/scope/core/chat"
	"github.com/Tangerg/scope/core/tool"
	otelchat "github.com/Tangerg/scope/otel/chat"
)

type observedDiscoveryModel struct{}

func (observedDiscoveryModel) SupportsToolDiscovery(mode chat.ToolDiscoveryMode) bool {
	return mode == chat.ToolDiscoveryHosted
}

func (observedDiscoveryModel) Call(context.Context, *chat.Request) (*chat.Response, error) {
	items := []chat.ToolDiscoveryItem{
		{Provider: "fixture", Kind: chat.ToolDiscoveryCall, Wire: []byte(`{"type":"call"}`)},
		{Provider: "fixture", Kind: chat.ToolDiscoveryOutput, Wire: []byte(`{"type":"empty-result"}`)},
		{Provider: "fixture", Kind: chat.ToolDiscoveryOutput, Wire: []byte(`{"type":"error"}`), IsError: true},
	}
	parts := make([]chat.Part, len(items))
	for i, item := range items {
		parts[i] = chat.NewToolDiscoveryPart(item)
	}
	return chat.NewResponse(new(chat.NewAssistantMessage(parts...)), chat.FinishReasonStop, nil)
}

func TestChatDiscoveryObservationPreservesCapability(t *testing.T) {
	recorder := tracetest.NewSpanRecorder()
	tracer := sdktrace.NewTracerProvider(sdktrace.WithSpanProcessor(recorder))
	t.Cleanup(func() { _ = tracer.Shutdown(context.Background()) })
	middleware, err := otelchat.NewMiddleware(otelchat.MiddlewareConfig{Provider: "fixture", TracerProvider: tracer})
	if err != nil {
		t.Fatal(err)
	}
	wrapped := middleware.Call(observedDiscoveryModel{})
	capabilities, ok := wrapped.(chat.ToolDiscoverySupport)
	if !ok || !capabilities.SupportsToolDiscovery(chat.ToolDiscoveryHosted) || capabilities.SupportsToolDiscovery(chat.ToolDiscoveryClient) {
		t.Fatal("telemetry changed native capability")
	}
	request := &chat.Request{Messages: []chat.Message{chat.NewUserMessage(chat.NewTextPart("find a tool"))},
		Discovery: &chat.ToolDiscovery{Mode: chat.ToolDiscoveryHosted, Deferred: []tool.Definition{{Name: "lookup", InputSchema: jsonschema.MustParse([]byte(`{"type":"object"}`))}}}}
	if _, callErr := wrapped.Call(t.Context(), request); callErr != nil {
		t.Fatal(callErr)
	}
	spans := recorder.Ended()
	if len(spans) != 1 {
		t.Fatalf("span count %d", len(spans))
	}
	attrs := attribute.NewSet(spans[0].Attributes()...)
	for key, want := range map[attribute.Key]int64{
		"scope.discovery.call.count":     1,
		"scope.discovery.result.count":   2,
		"scope.discovery.empty.count":    1,
		"scope.discovery.failed.count":   1,
		"scope.discovery.deferred.count": 1,
	} {
		value, found := attrs.Value(key)
		if !found || value.AsInt64() != want {
			t.Fatalf("%s = %v, want %d", key, value, want)
		}
	}
}
