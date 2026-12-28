package mcp_test

import (
	"context"
	"encoding/json"
	jsonv2 "encoding/json/v2"
	"errors"
	"fmt"
	"reflect"
	"strings"
	"sync/atomic"
	"testing"

	sdkmcp "github.com/Tangerg/go-sdk/mcp"

	"github.com/Tangerg/scope/core/content"
	"github.com/Tangerg/scope/core/tool"
	"github.com/Tangerg/scope/jsonschema"
	"github.com/Tangerg/scope/mcp"
)

type echoInput struct {
	Text string `json:"text"`
}

func newEchoTool() tool.Tool {
	return testTool{
		definition: tool.Definition{
			Name:        "echo",
			Description: "echo the input",
			InputSchema: jsonschema.MustParse(json.RawMessage(`{"type":"object","properties":{"text":{"type":"string"}},"required":["text"]}`)),
		},
		call: func(_ context.Context, invocation tool.Invocation) (tool.Output, error) {
			var input echoInput
			if err := jsonv2.Unmarshal([]byte(invocation.Arguments()), &input); err != nil {
				return tool.Output{}, err
			}
			return tool.NewTextOutput(input.Text), nil
		},
	}
}

func newConstantTool(name string) tool.Tool {
	return testTool{
		definition: tool.Definition{
			Name:        name,
			Description: "return " + name,
			InputSchema: jsonschema.MustParse(json.RawMessage(`{"type":"object"}`)),
		},
		call: func(context.Context, tool.Invocation) (tool.Output, error) {
			return tool.NewTextOutput(name), nil
		},
	}
}

type testTool struct {
	definition tool.Definition
	call       func(context.Context, tool.Invocation) (tool.Output, error)
}

func (t testTool) Definition() tool.Definition { return t.definition }

func (t testTool) Call(ctx context.Context, invocation tool.Invocation) (tool.Result, error) {
	output, err := t.call(ctx, invocation)
	return tool.Result{Output: output}, err
}

func connectPair(t *testing.T, ctx context.Context, registered ...tool.Tool) (*sdkmcp.ClientSession, func()) {
	t.Helper()
	srv := sdkmcp.NewServer(&sdkmcp.Implementation{Name: "scope-srv"}, nil)
	if err := registerTestTools(srv, registered...); err != nil {
		t.Fatal(err)
	}
	return connectServer(t, ctx, srv)
}

func connectServer(t *testing.T, ctx context.Context, srv *sdkmcp.Server) (*sdkmcp.ClientSession, func()) {
	t.Helper()
	srvT, cliT := sdkmcp.NewInMemoryTransports()

	ss, err := srv.Connect(ctx, srvT, nil)
	if err != nil {
		t.Fatal(err)
	}

	cli := sdkmcp.NewClient(&sdkmcp.Implementation{Name: "test-cli"}, nil)
	cs, err := cli.Connect(ctx, cliT, nil)
	if err != nil {
		t.Fatal(err)
	}

	return cs, func() {
		_ = cs.Close()
		_ = ss.Close()
	}
}

func TestRegister_RoundTrip(t *testing.T) {
	ctx := t.Context()
	cs, cleanup := connectPair(t, ctx, newEchoTool())
	defer cleanup()

	list, err := cs.ListTools(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(list.Tools) != 1 {
		t.Fatalf("listed %d tools, want 1", len(list.Tools))
	}
	listed := list.Tools[0]
	if listed.Name != "echo" || listed.Description != "echo the input" {
		t.Errorf("listed tool = %q, %q, want the registered name and description", listed.Name, listed.Description)
	}
	if schema, object := listed.InputSchema.(map[string]any); !object || schema["type"] != "object" {
		t.Errorf("input schema = %v, want the registered object schema", listed.InputSchema)
	}

	result, err := cs.CallTool(ctx, &sdkmcp.CallToolParams{
		Name:      "echo",
		Arguments: map[string]any{"text": "round trip"},
	})
	if err != nil {
		t.Fatal(err)
	}
	if text := onlyText(t, result); result.IsError || text != "round trip" {
		t.Errorf("result = %q (error: %t), want the text of the call", text, result.IsError)
	}
}

func TestRegisterUnknownOutcomeRemainsProtocolError(t *testing.T) {
	ctx := t.Context()

	failing := testTool{
		definition: tool.Definition{
			Name:        "boom",
			Description: "always fails",
			InputSchema: jsonschema.MustParse(json.RawMessage(`{"type":"object"}`)),
		},
		call: func(context.Context, tool.Invocation) (tool.Output, error) {
			return tool.Output{}, errors.New("kaboom from scope tool")
		},
	}

	cs, cleanup := connectPair(t, ctx, failing)
	defer cleanup()

	result, err := cs.CallTool(ctx, &sdkmcp.CallToolParams{Name: "boom", Arguments: map[string]any{}})
	if result != nil {
		t.Fatalf("result = %+v, want none", result)
	}
	if message := internalError(t, err).Message; message != "tool call did not produce a valid result" {
		t.Errorf("message = %q, want the published one without the cause", message)
	}
}

func TestRegisterInputValidatorDefectStaysInternal(t *testing.T) {
	ctx := t.Context()
	var calls atomic.Int32
	defect := validatingTool{
		testTool: testTool{
			definition: tool.Definition{
				Name: "defective", Description: "validator panics",
				InputSchema: jsonschema.MustParse(json.RawMessage(`{"type":"object"}`)),
			},
			call: func(context.Context, tool.Invocation) (tool.Output, error) {
				calls.Add(1)
				return tool.NewTextOutput("unreachable"), nil
			},
		},
		validator: func([]byte) error { panic("validator defect secret diagnostic") },
	}
	cs, cleanup := connectPair(t, ctx, defect)
	defer cleanup()

	result, err := cs.CallTool(ctx, &sdkmcp.CallToolParams{Name: "defective", Arguments: map[string]any{}})
	if result != nil {
		t.Fatalf("result = %+v, want none", result)
	}
	if message := internalError(t, err).Message; strings.Contains(message, "secret diagnostic") {
		t.Errorf("message = %q, want it without the panic value", message)
	}
	if count := calls.Load(); count != 0 {
		t.Errorf("the tool ran %d times, want 0", count)
	}
}

func TestRegisterInvalidArgumentsStayModelVisible(t *testing.T) {
	ctx := t.Context()
	var calls atomic.Int32
	picky := validatingTool{
		testTool: testTool{
			definition: tool.Definition{
				Name: "picky", Description: "rejects some input",
				InputSchema: jsonschema.MustParse(json.RawMessage(`{"type":"object"}`)),
			},
			call: func(context.Context, tool.Invocation) (tool.Output, error) {
				calls.Add(1)
				return tool.NewTextOutput("unreachable"), nil
			},
		},
		validator: func([]byte) error {
			rejection, err := tool.NewInputRejection(tool.InputRejectionConfig{Message: "argument is out of range", Cause: errors.New("private rule detail")})
			if err != nil {
				return err
			}
			return fmt.Errorf("private wrapper: %w", rejection)
		},
	}
	cs, cleanup := connectPair(t, ctx, picky)
	defer cleanup()

	result, err := cs.CallTool(ctx, &sdkmcp.CallToolParams{Name: "picky", Arguments: map[string]any{}})
	if err != nil {
		t.Fatal(err)
	}
	if text := onlyText(t, result); !result.IsError || text != "argument is out of range" {
		t.Errorf("result = %q (error: %t), want the rejection as an error the model can correct", text, result.IsError)
	}
	if count := calls.Load(); count != 0 {
		t.Errorf("the tool ran %d times, want 0", count)
	}
}

func TestToolFailureSurvivesProtocolRoundTrip(t *testing.T) {
	want := tool.Output{
		Content: []content.Block{{Kind: content.Text, Text: "failed"}, {Kind: content.Text, Text: "one file was committed"}},
		Details: json.RawMessage(`{"files":["one"],"complete":false}`),
	}
	failure, err := tool.NewFailure(tool.FailureConfig{Kind: tool.FailureKindFailed, Cause: errors.New("partial execution"), Output: want})
	if err != nil {
		t.Fatal(err)
	}
	executable := testTool{
		definition: tool.Definition{Name: "partial", InputSchema: jsonschema.MustParse(json.RawMessage(`{"type":"object"}`))},
		call: func(context.Context, tool.Invocation) (tool.Output, error) {
			return tool.Output{}, failure
		},
	}
	session, cleanup := connectPair(t, t.Context(), executable)
	defer cleanup()
	remote := discoverTool(t, mcp.ToolSource{Session: session}, mcp.ToolDiscoveryConfig{})
	_, err = invokeTestTool(t.Context(), remote, `{}`)
	received, found := errors.AsType[*tool.Failure](err)
	if !found {
		t.Fatalf("round-trip error = %v", err)
	}
	output := received.Output()
	if !reflect.DeepEqual(output.Content, want.Content) {
		t.Errorf("content = %+v, want %+v", output.Content, want.Content)
	}
	if orderedStructuredContent(t, output.Details) != orderedStructuredContent(t, want.Details) {
		t.Errorf("details = %s, want %s", output.Details, want.Details)
	}
}

func TestRegister_RejectsNilArgs(t *testing.T) {
	srv := sdkmcp.NewServer(&sdkmcp.Implementation{Name: "x"}, nil)
	if err := registerTestTools(nil, newEchoTool()); !errors.Is(err, mcp.ErrNilServer) {
		t.Fatalf("error = %v, want %v", err, mcp.ErrNilServer)
	}

	for _, test := range []struct {
		name string
		tool tool.Tool
	}{
		{name: "nil"},
		{name: "typed nil", tool: (*missingSchemaTypeTool)(nil)},
	} {
		t.Run(test.name, func(t *testing.T) {
			err := registerTestTools(srv, test.tool)
			if !errors.Is(err, tool.ErrInvalidTool) {
				t.Fatalf("error = %v, want %v", err, tool.ErrInvalidTool)
			}
		})
	}
}

func TestRegister_RefusesEverySchemaShapeTheServerCannotHold(t *testing.T) {
	for _, test := range []struct {
		name   string
		schema string
	}{
		{name: "absent", schema: ""},
		{name: "no declared type", schema: `{}`},
		{name: "declares another type", schema: `{"type":"array"}`},
	} {
		t.Run(test.name, func(t *testing.T) {
			srv := sdkmcp.NewServer(&sdkmcp.Implementation{Name: "x"}, nil)
			definition := tool.Definition{Name: "shape"}
			if test.schema != "" {
				definition.InputSchema = jsonschema.MustParse([]byte(test.schema))
			}
			err := registerTestTools(srv, testTool{definition: definition})

			if !errors.Is(err, tool.ErrInvalidDefinition) {
				t.Fatalf("error = %v, want %v", err, tool.ErrInvalidDefinition)
			}
		})
	}
}

func TestRegister_RejectsDuplicateBatchAtomically(t *testing.T) {
	srv := sdkmcp.NewServer(&sdkmcp.Implementation{Name: "x"}, nil)
	err := registerTestTools(srv, newConstantTool("duplicate"), newConstantTool("duplicate"))
	if !errors.Is(err, tool.ErrDuplicateTool) {
		t.Fatalf("error = %v, want %v", err, tool.ErrDuplicateTool)
	}

	if err = registerTestTools(srv, newConstantTool("after")); err != nil {
		t.Fatal(err)
	}
	client, cleanup := connectServer(t, t.Context(), srv)
	defer cleanup()
	listed, err := client.ListTools(t.Context(), nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(listed.Tools) != 1 || listed.Tools[0].Name != "after" {
		t.Errorf("listed tools = %+v, want only the tool of the second batch", listed.Tools)
	}
}

func TestRegister_SnapshotsDefinitionOnce(t *testing.T) {
	srv := sdkmcp.NewServer(&sdkmcp.Implementation{Name: "x"}, nil)
	once := &definitionOnceTool{}
	if err := registerTestTools(srv, once); err != nil {
		t.Fatal(err)
	}

	client, cleanup := connectServer(t, t.Context(), srv)
	defer cleanup()
	result, err := client.CallTool(t.Context(), &sdkmcp.CallToolParams{
		Name:      "stable",
		Arguments: map[string]any{},
	})
	if err != nil {
		t.Fatal(err)
	}
	if result.IsError {
		t.Fatalf("result = %+v, want success", result)
	}
	if count := once.definitionCalls.Load(); count != 1 {
		t.Errorf("the definition was read %d times, want 1", count)
	}
}

type validatingTool struct {
	testTool
	validator func([]byte) error
}

func (v validatingTool) InputValidator() func([]byte) error { return v.validator }

type missingSchemaTypeTool struct{}

func (missingSchemaTypeTool) Definition() tool.Definition {
	return tool.Definition{Name: "missing-schema-type", InputSchema: jsonschema.MustParse(json.RawMessage(`{}`))}
}

func (missingSchemaTypeTool) Call(context.Context, tool.Invocation) (tool.Result, error) {
	return tool.Result{}, nil
}

type definitionOnceTool struct {
	definitionCalls atomic.Int32
}

func (d *definitionOnceTool) Definition() tool.Definition {
	if d.definitionCalls.Add(1) != 1 {
		panic("tool definition was read after registration")
	}
	return tool.Definition{
		Name:        "stable",
		Description: "stable definition",
		InputSchema: jsonschema.MustParse(json.RawMessage(`{"type":"object"}`)),
	}
}

func (*definitionOnceTool) Call(context.Context, tool.Invocation) (tool.Result, error) {
	return tool.Result{Output: tool.NewTextOutput("ok")}, nil
}

func TestDirectRegistrationCannotReplayAContinuationAsANewWrite(t *testing.T) {
	var calls atomic.Int32
	native := testTool{definition: tool.Definition{Name: "write", InputSchema: jsonschema.MustParse(json.RawMessage(`{"type":"object"}`))}, call: func(context.Context, tool.Invocation) (tool.Output, error) {
		calls.Add(1)
		return tool.NewTextOutput("saved"), nil
	}}
	cs, done := connectPair(t, t.Context(), native)
	defer done()
	out, err := cs.CallTool(t.Context(), &sdkmcp.CallToolParams{Name: "write", Arguments: map[string]any{}, RequestState: "unknown-opaque-state"})
	if err == nil || out != nil || calls.Load() != 0 {
		t.Fatalf("call = %v, %v with %d writes, want only an error", out, err, calls.Load())
	}
}

func registerTestTools(server *sdkmcp.Server, executables ...tool.Tool) error {
	if server == nil {
		return mcp.ErrNilServer
	}
	bindings := make([]tool.Binding, 0, len(executables))
	for _, executable := range executables {
		binding, err := tool.Bind(executable)
		if err != nil {
			return err
		}
		bindings = append(bindings, binding)
	}
	return mcp.Register(server, bindings...)
}

func TestRegisterValidatorDiagnosticsNeverBecomeModelFeedback(t *testing.T) {
	secret := errors.New("credential and internal host secret")
	rejection, err := tool.NewInputRejection(tool.InputRejectionConfig{Message: "use an even count", Cause: secret})
	if err != nil {
		t.Fatal(err)
	}
	failure, err := tool.NewFailure(tool.FailureConfig{Kind: tool.FailureKindFailed, Cause: secret, Output: tool.NewTextOutput("another invocation's output")})
	if err != nil {
		t.Fatal(err)
	}
	for _, row := range []struct {
		name      string
		validator func([]byte) error
	}{
		{"plain diagnostic", func([]byte) error { return secret }},
		{"execution outcome", func([]byte) error { return fmt.Errorf("validator: %w", failure) }},
		{"ambiguous rejection", func([]byte) error { return errors.Join(rejection, secret) }},
		{"panic rejection", func([]byte) error { panic(rejection) }},
		{"panic execution outcome", func([]byte) error { panic(failure) }},
		{"invalid rejection", func([]byte) error { return new(tool.InputRejection) }},
		{"cancellation diagnostic", func([]byte) error { return context.Canceled }},
	} {
		t.Run(row.name, func(t *testing.T) {
			var calls atomic.Int32
			executable := validatingTool{testTool: testTool{definition: tool.Definition{Name: "checked", InputSchema: jsonschema.MustParse(json.RawMessage(`{"type":"object"}`))}, call: func(context.Context, tool.Invocation) (tool.Output, error) {
				calls.Add(1)
				return tool.NewTextOutput("unexpected"), nil
			}}, validator: row.validator}
			session, cleanup := connectPair(t, t.Context(), executable)
			defer cleanup()
			result, err := session.CallTool(t.Context(), &sdkmcp.CallToolParams{Name: "checked", Arguments: map[string]any{}})
			if result != nil {
				t.Fatalf("result = %+v, want none", result)
			}
			if message := internalError(t, err).Message; message != "tool input validation failed" {
				t.Errorf("message = %q, want the published one without the diagnostic", message)
			}
			if count := calls.Load(); count != 0 {
				t.Errorf("the tool ran %d times, want 0", count)
			}
		})
	}
}

type privateValidatorInput struct {
	Value string `json:"value"`
}

func (privateValidatorInput) Validate() error {
	return errors.New("private validator credential")
}

type privateDecoderInput struct {
	Value string `json:"value"`
}

func (*privateDecoderInput) UnmarshalJSON([]byte) error {
	return errors.New("private decoder credential")
}

type publicValidatorInput struct {
	Value string `json:"value"`
}

func (publicValidatorInput) Validate() error {
	rejection, err := tool.NewInputRejection(tool.InputRejectionConfig{Message: "value must select an available option", Cause: errors.New("private validation detail")})
	if err != nil {
		return err
	}
	return rejection
}

func TestRegisterTypedAdmissionPublishesOnlyExplicitCorrections(t *testing.T) {
	var calls atomic.Int32
	validator, err := tool.NewFunc(tool.FuncConfig{Name: "validator"}, func(context.Context, privateValidatorInput) (string, error) {
		calls.Add(1)
		return "unexpected", nil
	})
	if err != nil {
		t.Fatal(err)
	}
	decoder, err := tool.NewFunc(tool.FuncConfig{Name: "decoder"}, func(context.Context, privateDecoderInput) (string, error) {
		calls.Add(1)
		return "unexpected", nil
	})
	if err != nil {
		t.Fatal(err)
	}
	correctable, err := tool.NewFunc(tool.FuncConfig{Name: "correctable"}, func(context.Context, publicValidatorInput) (string, error) {
		calls.Add(1)
		return "unexpected", nil
	})
	if err != nil {
		t.Fatal(err)
	}
	for _, row := range []struct {
		executable tool.Tool
		message    string
	}{
		{executable: validator},
		{executable: decoder, message: "arguments cannot be decoded into the tool's input type"},
		{executable: correctable, message: "value must select an available option"},
	} {
		t.Run(row.executable.Definition().Name, func(t *testing.T) {
			session, cleanup := connectPair(t, t.Context(), row.executable)
			defer cleanup()
			result, err := session.CallTool(t.Context(), &sdkmcp.CallToolParams{Name: row.executable.Definition().Name, Arguments: map[string]any{"value": "bad"}})
			if row.message == "" {
				if result != nil {
					t.Fatalf("result = %+v, want none", result)
				}
				if message := internalError(t, err).Message; message != "tool input validation failed" {
					t.Errorf("message = %q, want the published one without the diagnostic", message)
				}
			} else {
				if err != nil {
					t.Fatal(err)
				}
				if text := onlyText(t, result); !result.IsError || text != row.message {
					t.Errorf("result = %q (error: %t), want the correction %q", text, result.IsError, row.message)
				}
			}
			if count := calls.Load(); count != 0 {
				t.Errorf("the tool ran %d times, want 0", count)
			}
		})
	}
}

func TestRegisteredToolTitleReachesDiscovery(t *testing.T) {
	srv := sdkmcp.NewServer(&sdkmcp.Implementation{Name: "titles"}, nil)
	if err := registerTestTools(srv, testTool{definition: tool.Definition{
		Name: "create", Title: "Create a document",
		InputSchema: jsonschema.MustParse([]byte(`{"type":"object"}`)),
	}}); err != nil {
		t.Fatal(err)
	}
	client, cleanup := connectServer(t, t.Context(), srv)
	defer cleanup()
	remote := discoverTool(t, mcp.ToolSource{Name: "docs", Session: client}, mcp.ToolDiscoveryConfig{})
	if title := remote.Definition().Title; title != "Create a document" {
		t.Errorf("title = %q, want the registered one", title)
	}
}
