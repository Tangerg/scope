package mcp

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"

	"github.com/Tangerg/go-sdk/jsonrpc"
	sdkmcp "github.com/Tangerg/go-sdk/mcp"
	"go.opentelemetry.io/otel/codes"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	"go.opentelemetry.io/otel/sdk/trace/tracetest"

	"github.com/Tangerg/scope/core/content"
	"github.com/Tangerg/scope/core/media"
	"github.com/Tangerg/scope/core/modeltest"
	"github.com/Tangerg/scope/core/tool"
	"github.com/Tangerg/scope/jsonschema"
)

func TestRoundTripErrorTelemetryExcludesContent(t *testing.T) {
	const privateDiagnostic = "private-tool-error-marker"
	recorder := recordTraceSpans(t)
	session := traceSession(t, traceTool{call: func() (tool.Result, error) { return tool.Result{}, errors.New(privateDiagnostic) }})
	binding, invocation := prepareTracedCall(t, session, ToolDiscoveryConfig{})
	_, err := binding.Call(t.Context(), invocation)
	if err == nil || strings.Contains(err.Error(), privateDiagnostic) {
		t.Fatalf("call error = %v, want one without the private diagnostic", err)
	}
	if _, definite := errors.AsType[*tool.Failure](err); definite {
		t.Fatalf("unknown outcome became definite: %v", err)
	}
	spans := recorder.Ended()
	if len(spans) != 2 {
		t.Fatalf("recorded %d spans, want 2", len(spans))
	}
	for _, span := range spans {
		class := "*errors.errorString"
		if span.Name() == "mcp.tool.call trace" {
			class = "*jsonrpc2.WireError"
		}
		assertFailedSpan(t, span, class, privateDiagnostic)
	}
}

// assertFailedSpan checks that span reports a failure by its class alone.
func assertFailedSpan(t *testing.T, span sdktrace.ReadOnlySpan, class, privateDiagnostic string) {
	t.Helper()
	if status := span.Status(); status.Code != codes.Error || status.Description != class {
		t.Errorf("status = %+v, want an error described as %s", status, class)
	}
	if recorded := fmt.Sprint(span.Attributes(), span.Events(), span.Status()); strings.Contains(recorded, privateDiagnostic) {
		t.Errorf("span records %s, want it without %q", recorded, privateDiagnostic)
	}
	found := false
	for _, attr := range span.Attributes() {
		if attr.Key == "error.type" {
			found = true
			if attr.Value.AsString() != class {
				t.Errorf("error.type = %s, want %s", attr.Value.AsString(), class)
			}
		}
	}
	if !found {
		t.Error("span is missing error.type")
	}
	events := span.Events()
	if len(events) != 1 || events[0].Name != "exception" || len(events[0].Attributes) != 1 {
		t.Fatalf("events = %v, want one exception event with only a type", events)
	}
	attr := events[0].Attributes[0]
	if attr.Key != "exception.type" || attr.Value.AsString() != class {
		t.Errorf("exception attribute = %v, want exception.type=%s", attr, class)
	}
}

type traceTool struct {
	call func() (tool.Result, error)
}

func (traceTool) Definition() tool.Definition {
	return tool.Definition{Name: "trace", InputSchema: jsonschema.MustParse([]byte(`{"type":"object"}`))}
}

func (t traceTool) Call(context.Context, tool.Invocation) (tool.Result, error) { return t.call() }

func traceSession(t *testing.T, executable tool.Tool) *sdkmcp.ClientSession {
	t.Helper()
	server := sdkmcp.NewServer(&sdkmcp.Implementation{Name: "trace-server"}, nil)
	binding, err := tool.Bind(executable)
	if err != nil {
		t.Fatal(err)
	}
	if err = Register(server, binding); err != nil {
		t.Fatal(err)
	}
	serverTransport, clientTransport := sdkmcp.NewInMemoryTransports()
	serverSession, err := server.Connect(t.Context(), serverTransport, nil)
	if err != nil {
		t.Fatal(err)
	}
	client := sdkmcp.NewClient(&sdkmcp.Implementation{Name: "trace-client"}, nil)
	clientSession, err := client.Connect(t.Context(), clientTransport, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := errors.Join(clientSession.Close(), serverSession.Close()); err != nil {
			t.Error(err)
		}
	})
	return clientSession
}

// prepareTracedCall prepares a call of the only tool of session.
func prepareTracedCall(t *testing.T, session *sdkmcp.ClientSession, config ToolDiscoveryConfig) (tool.Binding, tool.Invocation) {
	t.Helper()
	remote, err := modeltest.Collect(DiscoverTools(t.Context(), []ToolSource{{Session: session}}, config))
	if err != nil {
		t.Fatal(err)
	}
	if len(remote) != 1 {
		t.Fatalf("discovered %d tools, want 1", len(remote))
	}
	binding, err := tool.Bind(remote[0])
	if err != nil {
		t.Fatal(err)
	}
	invocation, err := binding.Contract().Prepare(tool.Request{Name: binding.Contract().Name(), Arguments: `{}`}, tool.Admission{})
	if err != nil {
		t.Fatal(err)
	}
	return binding, invocation
}

func recordTraceSpans(t *testing.T) *tracetest.SpanRecorder {
	t.Helper()
	recorder := tracetest.NewSpanRecorder()
	provider := sdktrace.NewTracerProvider(sdktrace.WithSampler(sdktrace.AlwaysSample()), sdktrace.WithSpanProcessor(recorder))
	previous := mcpTracer
	mcpTracer = provider.Tracer("test")
	t.Cleanup(func() {
		mcpTracer = previous
		if err := provider.Shutdown(context.Background()); err != nil {
			t.Error(err)
		}
	})
	return recorder
}

func TestClientPanicTelemetryPreservesPanicWithoutContent(t *testing.T) {
	const privateDiagnostic = "private-request-meta-panic"
	recorder := recordTraceSpans(t)
	session := traceSession(t, traceTool{call: func() (tool.Result, error) { return tool.Result{}, nil }})
	binding, invocation := prepareTracedCall(t, session, ToolDiscoveryConfig{
		RequestMeta: func(context.Context, tool.Invocation) sdkmcp.Meta { panic(privateDiagnostic) },
	})
	var panicked any
	func() {
		defer func() { panicked = recover() }()
		_, _ = binding.Call(t.Context(), invocation)
	}()
	if panicked != privateDiagnostic {
		t.Fatalf("recovered %v, want the original panic", panicked)
	}
	spans := recorder.Ended()
	if len(spans) != 1 {
		t.Fatalf("recorded %d spans, want 1", len(spans))
	}
	assertFailedSpan(t, spans[0], "panic", privateDiagnostic)
}

func TestServerTelemetryRecordsOneOutcome(t *testing.T) {
	const privateDiagnostic = "private-server-boundary-diagnostic"
	reference, err := media.NewReference("image/png", "provider-image")
	if err != nil {
		t.Fatal(err)
	}
	failure, err := tool.NewFailure(tool.FailureConfig{
		Kind: tool.FailureKindFailed, Cause: errors.New(privateDiagnostic),
		Output: tool.Output{Content: []content.Block{{Kind: content.Media, Media: reference}}},
	})
	if err != nil {
		t.Fatal(err)
	}
	for _, test := range []struct {
		name           string
		state          string
		call           func() (tool.Result, error)
		classification string
		code           int64
	}{
		{name: "unsolicited continuation", state: "unissued-state", call: func() (tool.Result, error) {
			return tool.Result{}, nil
		}, classification: "*jsonrpc2.WireError", code: jsonrpc.CodeInvalidParams},
		{name: "callback panic", call: func() (tool.Result, error) {
			panic(errors.New(privateDiagnostic))
		}, classification: "panic", code: jsonrpc.CodeInternalError},
		{name: "unrepresentable failure output", call: func() (tool.Result, error) {
			return tool.Result{}, failure
		}, classification: "*tool.Failure", code: jsonrpc.CodeInternalError},
		{name: "success", call: func() (tool.Result, error) {
			return tool.Result{Output: tool.NewTextOutput("done")}, nil
		}},
	} {
		t.Run(test.name, func(t *testing.T) {
			recorder := recordTraceSpans(t)
			session := traceSession(t, traceTool{call: test.call})
			result, callErr := session.CallTool(t.Context(), &sdkmcp.CallToolParams{
				Name: "trace", Arguments: map[string]any{}, RequestState: test.state,
			})
			spans := recorder.Ended()
			if len(spans) != 1 {
				t.Fatalf("recorded %d spans, want 1", len(spans))
			}
			if test.classification == "" {
				if callErr != nil || result == nil {
					t.Fatalf("call = %+v, %v, want a result", result, callErr)
				}
				if events, status := spans[0].Events(), spans[0].Status(); len(events) != 0 || status.Code == codes.Error {
					t.Fatalf("span of a successful call has events %v and status %+v", events, status)
				}
				return
			}
			protocolError, found := errors.AsType[*jsonrpc.Error](callErr)
			if !found || protocolError.Code != test.code || result != nil {
				t.Fatalf("call = %+v, %v, want only a protocol error with code %d", result, callErr, test.code)
			}
			if strings.Contains(callErr.Error(), privateDiagnostic) {
				t.Fatalf("call error = %v, want it without the private diagnostic", callErr)
			}
			assertFailedSpan(t, spans[0], test.classification, privateDiagnostic)
		})
	}
}
