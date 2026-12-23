package mcp_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"testing"

	"github.com/Tangerg/scope/jsonschema"

	"github.com/Tangerg/go-sdk/jsonrpc"
	sdkmcp "github.com/Tangerg/go-sdk/mcp"

	"github.com/Tangerg/scope/core/tool"
)

func TestACallWithoutAResultTellsOnlyTheHostWhy(t *testing.T) {
	private := errors.New("private-tool-defect")
	failure, err := tool.NewFailure(tool.FailureConfig{Kind: tool.FailureKindFailed, Cause: private, Output: tool.NewTextOutput(private.Error())})
	if err != nil {
		t.Fatal(err)
	}
	for _, test := range []struct {
		name     string
		validate func([]byte) error
		call     func(context.Context, tool.Invocation) (tool.Output, error)
	}{
		{name: "unknown outcome", call: func(context.Context, tool.Invocation) (tool.Output, error) { return tool.Output{}, private }},
		{name: "panic", call: func(context.Context, tool.Invocation) (tool.Output, error) { panic(private) }},
		{name: "panic with text", call: func(context.Context, tool.Invocation) (tool.Output, error) { panic(private.Error()) }},
		{name: "panic with a failure is not an observed outcome", call: func(context.Context, tool.Invocation) (tool.Output, error) { panic(failure) }},
		{name: "validator defect", validate: func([]byte) error { return private }},
	} {
		t.Run(test.name, func(t *testing.T) {
			server := sdkmcp.NewServer(&sdkmcp.Implementation{Name: "host"}, nil)
			observed := make(chan error, 1)
			server.AddReceivingMiddleware(func(next sdkmcp.MethodHandler) sdkmcp.MethodHandler {
				return func(ctx context.Context, method string, request sdkmcp.Request) (sdkmcp.Result, error) {
					result, err := next(ctx, method, request)
					if method == "tools/call" {
						observed <- err
					}
					return result, err
				}
			})
			defective := testTool{definition: tool.Definition{Name: "defective", InputSchema: jsonschema.MustParse(json.RawMessage(`{"type":"object"}`))}, call: test.call}
			var registered tool.Tool = defective
			if test.validate != nil {
				registered = validatingTool{testTool: defective, validator: test.validate}
			}
			if err := registerTestTools(server, registered); err != nil {
				t.Fatal(err)
			}
			cs, close := connectServer(t, t.Context(), server)
			defer close()
			result, err := cs.CallTool(t.Context(), &sdkmcp.CallToolParams{Name: "defective", Arguments: map[string]any{}})
			public, found := errors.AsType[*jsonrpc.Error](err)
			if result != nil || !found || public.Code != jsonrpc.CodeInternalError || strings.Contains(err.Error(), private.Error()) || len(public.Data) != 0 {
				t.Fatalf("want bounded internal protocol error; got result=%v error=%v", result, err)
			}
			causes, found := errors.AsType[interface {
				error
				Unwrap() []error
			}](<-observed)
			if !found {
				t.Fatal("the Host cannot unwrap the failure")
			}
			told := fmt.Sprint(causes.Unwrap())
			if defect, found := errors.AsType[*tool.InputValidationError](causes); found {
				told = defect.Cause().Error()
			}
			if !strings.Contains(told, private.Error()) {
				t.Fatalf("the Host reads %q, without the cause", told)
			}
		})
	}
}

func TestRegisterAdmitsAllSDKAnnotationsBeforeCatalogMutation(t *testing.T) {
	server := sdkmcp.NewServer(&sdkmcp.Implementation{Name: "admission"}, nil)
	if err := registerTestTools(server, newConstantTool("existing")); err != nil {
		t.Fatal(err)
	}
	invalid := testTool{definition: tool.Definition{Name: "z_bad", InputSchema: jsonschema.MustParse(json.RawMessage(`{"type":"object","properties":{"x":{"type":"string","x-mcp-header":"bad header"}}}`))}}
	var registrationError error
	var defect any
	func() {
		defer func() { defect = recover() }()
		registrationError = registerTestTools(server, newConstantTool("a_good"), invalid)
	}()
	cs, close := connectServer(t, t.Context(), server)
	defer close()
	listed, err := cs.ListTools(t.Context(), nil)
	if err != nil {
		t.Fatal(err)
	}
	if defect != nil || registrationError == nil || len(listed.Tools) != 1 || listed.Tools[0].Name != "existing" {
		t.Fatalf("Register violated atomic error boundary: panic=%v returned_error=%v registered_tool_count=%d", defect, registrationError, len(listed.Tools))
	}
}
