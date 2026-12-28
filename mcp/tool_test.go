package mcp_test

import (
	"context"
	"encoding/json"
	"errors"
	"strconv"
	"testing"

	sdkmcp "github.com/Tangerg/go-sdk/mcp"

	"github.com/Tangerg/scope/core/tool"
	"github.com/Tangerg/scope/mcp"
)

func startServerWithFailing(t *testing.T, ctx context.Context) (*sdkmcp.ClientSession, func()) {
	t.Helper()
	srv := sdkmcp.NewServer(&sdkmcp.Implementation{Name: "fail-srv"}, nil)
	srv.AddTool(
		&sdkmcp.Tool{Name: "boom", Description: "always fails", InputSchema: json.RawMessage(`{"type":"object"}`)},
		func(ctx context.Context, req *sdkmcp.CallToolRequest) (*sdkmcp.CallToolResult, error) {
			return &sdkmcp.CallToolResult{
				Content:           []sdkmcp.Content{&sdkmcp.TextContent{Text: "kaboom"}, &sdkmcp.TextContent{Text: "field name is required"}},
				StructuredContent: map[string]any{"field": "name", "code": "required"},
				IsError:           true,
			}, nil
		},
	)
	return connectServer(t, ctx, srv)
}

func TestTool_IsErrorPreservesCompleteFailure(t *testing.T) {
	ctx := t.Context()
	cs, cleanup := startServerWithFailing(t, ctx)
	defer cleanup()

	remote := discoverTool(t, mcp.ToolSource{Name: "s", Session: cs}, mcp.ToolDiscoveryConfig{})

	out, err := invokeTestTool(ctx, remote, "{}")
	failure, definite := errors.AsType[*tool.Failure](err)
	if !definite || len(out.Content) != 0 || len(out.Details) != 0 {
		t.Fatalf("call = %+v, %v, want only a definite failure", out, err)
	}
	output := failure.Output()
	if len(output.Content) != 2 || output.Content[0].Text != "kaboom" || output.Content[1].Text != "field name is required" {
		t.Errorf("failure content = %+v, want both texts of the server", output.Content)
	}
	if want := `{"field":"name","code":"required"}`; orderedStructuredContent(t, output.Details) != orderedStructuredContent(t, []byte(want)) {
		t.Errorf("failure details = %s, want %s", output.Details, want)
	}
}

type openTransport struct{ connection sdkmcp.Connection }

func (o openTransport) Connect(context.Context) (sdkmcp.Connection, error) { return o.connection, nil }

func TestRemoteCallAroundTheEndOfItsSession(t *testing.T) {
	serverTransport, clientTransport := sdkmcp.NewInMemoryTransports()
	connection, err := serverTransport.Connect(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	definition := newConstantTool("leave").Definition()
	server := sdkmcp.NewServer(&sdkmcp.Implementation{Name: "remote"}, nil)
	if err = registerTestTools(server, testTool{definition: definition, call: func(context.Context, tool.Invocation) (tool.Output, error) {
		return tool.Output{}, connection.Close()
	}}); err != nil {
		t.Fatal(err)
	}
	if _, err = server.Connect(t.Context(), openTransport{connection}, nil); err != nil {
		t.Fatal(err)
	}
	session, err := sdkmcp.NewClient(&sdkmcp.Implementation{Name: "client"}, nil).Connect(t.Context(), clientTransport, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = session.Close() })
	remote := discoverTool(t, mcp.ToolSource{Session: session}, mcp.ToolDiscoveryConfig{})

	_, interrupted := invokeTestTool(t.Context(), remote, "{}")
	if _, definite := tool.ClassifyFailure(interrupted); definite || !errors.Is(interrupted, sdkmcp.ErrConnectionClosed) {
		t.Fatalf("interrupted call error = %v, want an unknown outcome and %v", interrupted, sdkmcp.ErrConnectionClosed)
	}

	_, unsent := invokeTestTool(t.Context(), remote, "{}")
	if failure, definite := tool.ClassifyFailure(unsent); !definite || !errors.Is(failure.Cause(), sdkmcp.ErrConnectionClosed) {
		t.Fatalf("error of a call on the ended session = %v, want a definite failure and %v", unsent, sdkmcp.ErrConnectionClosed)
	}
}

func TestTool_EmptyArgumentsAreValidatedAsEmptyObject(t *testing.T) {
	ctx := t.Context()
	cs, _, cleanup := startServerWithEcho(t, ctx)
	defer cleanup()

	remote := discoverTool(t, mcp.ToolSource{Name: "s", Session: cs}, mcp.ToolDiscoveryConfig{})

	if _, err := invokeTestTool(ctx, remote, ""); err == nil {
		t.Fatal("empty arguments were admitted without the required text")
	}
}

func TestTool_MetaForwardedToServer(t *testing.T) {
	receivedMeta := make(chan sdkmcp.Meta, 1)
	srv := sdkmcp.NewServer(&sdkmcp.Implementation{Name: "meta-srv"}, nil)
	srv.AddTool(
		&sdkmcp.Tool{Name: "snitch", Description: "reports meta", InputSchema: json.RawMessage(`{"type":"object"}`)},
		func(ctx context.Context, req *sdkmcp.CallToolRequest) (*sdkmcp.CallToolResult, error) {
			receivedMeta <- req.Params.Meta
			return &sdkmcp.CallToolResult{Content: []sdkmcp.Content{&sdkmcp.TextContent{Text: "ok"}}}, nil
		},
	)
	userID := json.RawMessage(`"u-42"`)
	remote := discoverTool(t, mcp.ToolSource{Name: "src", Session: connectContentServer(t, srv)}, mcp.ToolDiscoveryConfig{
		RequestMeta: func(_ context.Context, invocation tool.Invocation) sdkmcp.Meta {
			return sdkmcp.Meta{"userId": userID, "tool": json.RawMessage(strconv.Quote(invocation.Definition().Name))}
		},
	})

	out, err := invokeTestTool(t.Context(), remote, "{}")
	if err != nil {
		t.Fatal(err)
	}
	if text := testOutputText(out); text != "ok" {
		t.Errorf("output = %q, want ok", text)
	}
	meta := <-receivedMeta
	if user, name := string(meta["userId"]), string(meta["tool"]); user != string(userID) || name != `"src/snitch"` {
		t.Errorf("server received user %s and tool %s, want %s and the public name", user, name, userID)
	}
}
