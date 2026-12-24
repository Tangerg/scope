package mcp_test

import (
	"context"
	"encoding/json"
	"errors"
	"strconv"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	sdkmcp "github.com/Tangerg/go-sdk/mcp"

	"github.com/Tangerg/scope/core/modeltest"
	"github.com/Tangerg/scope/core/tool"
	scopemcp "github.com/Tangerg/scope/mcp"
)

func startServerWithFailing(t *testing.T, ctx context.Context) (*sdkmcp.ClientSession, func()) {
	t.Helper()
	srvT, cliT := sdkmcp.NewInMemoryTransports()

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
	ss, err := srv.Connect(ctx, srvT, nil)
	require.NoError(t, err)

	cli := sdkmcp.NewClient(&sdkmcp.Implementation{Name: "fail-cli"}, nil)
	cs, err := cli.Connect(ctx, cliT, nil)
	require.NoError(t, err)

	return cs, func() {
		_ = cs.Close()
		_ = ss.Close()
	}
}

func TestTool_IsErrorPreservesCompleteFailure(t *testing.T) {
	ctx := t.Context()
	cs, cleanup := startServerWithFailing(t, ctx)
	defer cleanup()

	tools, err := modeltest.Collect(scopemcp.DiscoverTools(ctx, []scopemcp.ToolSource{{Name: "s", Session: cs}}, scopemcp.ToolDiscoveryConfig{}))
	require.NoError(t, err)
	require.Len(t, tools, 1)

	callable := tools[0]
	out, err := invokeTestTool(ctx, callable, "{}")
	require.Error(t, err)
	assert.Empty(t, out)

	failure, ok := errors.AsType[*tool.Failure](err)
	require.True(t, ok, "expected tool.Failure, got %v", err)
	content := failure.Output()
	require.Len(t, content.Content, 2)
	assert.Equal(t, "kaboom", content.Content[0].Text)
	assert.Equal(t, "field name is required", content.Content[1].Text)
	assert.JSONEq(t, `{"field":"name","code":"required"}`, string(content.Details))
}

type openTransport struct{ connection sdkmcp.Connection }

func (o openTransport) Connect(context.Context) (sdkmcp.Connection, error) { return o.connection, nil }

func TestRemoteCallAroundTheEndOfItsSession(t *testing.T) {
	serverTransport, clientTransport := sdkmcp.NewInMemoryTransports()
	connection, err := serverTransport.Connect(t.Context())
	require.NoError(t, err)
	definition := newConstantTool("leave").Definition()
	server := sdkmcp.NewServer(&sdkmcp.Implementation{Name: "remote"}, nil)
	require.NoError(t, registerTestTools(server, testTool{definition: definition, call: func(context.Context, tool.Invocation) (tool.Output, error) {
		return tool.Output{}, connection.Close()
	}}))
	_, err = server.Connect(t.Context(), openTransport{connection}, nil)
	require.NoError(t, err)
	session, err := sdkmcp.NewClient(&sdkmcp.Implementation{Name: "client"}, nil).Connect(t.Context(), clientTransport, nil)
	require.NoError(t, err)
	t.Cleanup(func() { _ = session.Close() })
	tools, err := modeltest.Collect(scopemcp.DiscoverTools(t.Context(), []scopemcp.ToolSource{{Session: session}}, scopemcp.ToolDiscoveryConfig{}))
	require.NoError(t, err)
	require.Len(t, tools, 1)

	_, interrupted := invokeTestTool(t.Context(), tools[0], "{}")
	require.ErrorIs(t, interrupted, sdkmcp.ErrConnectionClosed)
	_, definite := tool.ClassifyFailure(interrupted)
	require.False(t, definite, "interrupted call = %v", interrupted)

	_, unsent := invokeTestTool(t.Context(), tools[0], "{}")
	failure, definite := tool.ClassifyFailure(unsent)
	require.True(t, definite, "call on the ended session = %v", unsent)
	require.ErrorIs(t, failure.Cause(), sdkmcp.ErrConnectionClosed)
}

func TestTool_EmptyArgumentsAreValidatedAsEmptyObject(t *testing.T) {
	ctx := t.Context()
	cs, _, cleanup := startServerWithEcho(t, ctx)
	defer cleanup()

	tools, err := modeltest.Collect(scopemcp.DiscoverTools(ctx, []scopemcp.ToolSource{{Name: "s", Session: cs}}, scopemcp.ToolDiscoveryConfig{}))
	require.NoError(t, err)

	callable := tools[0]

	_, err = invokeTestTool(ctx, callable, "")
	require.Error(t, err)
}

func TestTool_MetaForwardedToServer(t *testing.T) {
	ctx := t.Context()
	srvT, cliT := sdkmcp.NewInMemoryTransports()

	receivedMeta := make(chan sdkmcp.Meta, 1)
	srv := sdkmcp.NewServer(&sdkmcp.Implementation{Name: "meta-srv"}, nil)
	srv.AddTool(
		&sdkmcp.Tool{Name: "snitch", Description: "reports meta", InputSchema: json.RawMessage(`{"type":"object"}`)},
		func(ctx context.Context, req *sdkmcp.CallToolRequest) (*sdkmcp.CallToolResult, error) {
			receivedMeta <- req.Params.Meta
			return &sdkmcp.CallToolResult{Content: []sdkmcp.Content{&sdkmcp.TextContent{Text: "ok"}}}, nil
		},
	)
	ss, err := srv.Connect(ctx, srvT, nil)
	require.NoError(t, err)
	defer ss.Close()

	cli := sdkmcp.NewClient(&sdkmcp.Implementation{Name: "meta-cli"}, nil)
	cs, err := cli.Connect(ctx, cliT, nil)
	require.NoError(t, err)
	defer cs.Close()

	userID := json.RawMessage(`"u-42"`)
	tools, err := modeltest.Collect(scopemcp.DiscoverTools(ctx, []scopemcp.ToolSource{{Name: "src", Session: cs}}, scopemcp.ToolDiscoveryConfig{
		RequestMeta: func(_ context.Context, invocation tool.Invocation) sdkmcp.Meta {
			return sdkmcp.Meta{"userId": userID, "tool": json.RawMessage(strconv.Quote(invocation.Definition().Name))}
		},
	}))
	require.NoError(t, err)

	out, err := invokeTestTool(ctx, tools[0], "{}")
	require.NoError(t, err)
	assert.Equal(t, "ok", testOutputText(out))

	got := <-receivedMeta
	assert.JSONEq(t, `"u-42"`, string(got["userId"]))
	assert.JSONEq(t, `"src/snitch"`, string(got["tool"]))
}
