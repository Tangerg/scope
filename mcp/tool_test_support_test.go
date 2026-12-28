package mcp_test

import (
	"context"
	"errors"
	"testing"

	"github.com/Tangerg/go-sdk/jsonrpc"
	sdkmcp "github.com/Tangerg/go-sdk/mcp"

	"github.com/Tangerg/scope/core/modeltest"
	"github.com/Tangerg/scope/core/tool"
	"github.com/Tangerg/scope/mcp"
)

// connectServer returns a client of server that is closed when the test ends.
func connectServer(t *testing.T, server *sdkmcp.Server) *sdkmcp.ClientSession {
	t.Helper()
	serverTransport, clientTransport := sdkmcp.NewInMemoryTransports()
	serverSession, err := server.Connect(t.Context(), serverTransport, nil)
	if err != nil {
		t.Fatal(err)
	}
	client := sdkmcp.NewClient(&sdkmcp.Implementation{Name: "test-client"}, nil)
	session, err := client.Connect(t.Context(), clientTransport, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := errors.Join(session.Close(), serverSession.Close()); err != nil {
			t.Error(err)
		}
	})
	return session
}

// discoverTool returns the tool of a source that has only one.
func discoverTool(t *testing.T, source mcp.ToolSource, config mcp.ToolDiscoveryConfig) mcp.RemoteTool {
	t.Helper()
	tools, err := modeltest.Collect(mcp.DiscoverTools(t.Context(), []mcp.ToolSource{source}, config))
	if err != nil {
		t.Fatal(err)
	}
	if len(tools) != 1 {
		t.Fatalf("discovered %d tools, want 1", len(tools))
	}
	return tools[0]
}

// internalError returns the protocol error in err, which must report an internal
// error and carry no data.
func internalError(t *testing.T, err error) *jsonrpc.Error {
	t.Helper()
	protocolError, found := errors.AsType[*jsonrpc.Error](err)
	if !found || protocolError.Code != jsonrpc.CodeInternalError || len(protocolError.Data) != 0 {
		t.Fatalf("call error = %v, want an internal protocol error without data", err)
	}
	return protocolError
}

// onlyText returns the text of a result that has only one text block.
func onlyText(t *testing.T, result *sdkmcp.CallToolResult) string {
	t.Helper()
	if result != nil && len(result.Content) == 1 {
		if block, text := result.Content[0].(*sdkmcp.TextContent); text {
			return block.Text
		}
	}
	t.Fatalf("result = %+v, want one text block", result)
	return ""
}

func prepareTestTool(executable tool.Tool, arguments string) (tool.Binding, tool.Invocation, error) {
	binding, err := tool.Bind(executable)
	if err != nil {
		return tool.Binding{}, tool.Invocation{}, err
	}
	invocation, err := binding.Contract().Prepare(tool.Request{Name: binding.Contract().Definition().Name, Arguments: arguments}, tool.Admission{})
	return binding, invocation, err
}

func invokeTestTool(ctx context.Context, executable tool.Tool, arguments string) (tool.Output, error) {
	binding, invocation, err := prepareTestTool(executable, arguments)
	if err != nil {
		return tool.Output{}, err
	}
	result, err := binding.Call(ctx, invocation)
	return result.Output, err
}

func testOutputText(output tool.Output) string {
	text, _ := output.Text()
	return text
}
