package mcp_test

import (
	"context"
	"encoding/json"
	"sync"
	"testing"

	"github.com/Tangerg/scope/jsonschema"

	sdkmcp "github.com/Tangerg/go-sdk/mcp"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	toolcontract "github.com/Tangerg/scope/core/tool"
)

type progressTool struct{}

func (progressTool) Definition() toolcontract.Definition {
	return toolcontract.Definition{
		Name:        "progress_demo",
		Description: "Reports progress + log lines",
		InputSchema: jsonschema.MustParse(json.RawMessage(`{"type":"object","properties":{},"additionalProperties":false}`)),
	}
}

func (progressTool) Call(ctx context.Context, _ toolcontract.Invocation) (toolcontract.Result, error) {
	for i := range 3 {
		if err := toolcontract.ReportProgress(ctx, toolcontract.Progress{Completed: float64(i + 1), Total: 3, Message: "step"}); err != nil {
			return toolcontract.Result{}, err
		}
	}
	return toolcontract.Result{Output: toolcontract.NewTextOutput("ok")}, nil
}

func TestServedToolReportsProgressToTheRequestingClient(t *testing.T) {
	ctx := t.Context()

	var mu sync.Mutex
	var progress []sdkmcp.ProgressNotificationParams

	server := sdkmcp.NewServer(&sdkmcp.Implementation{Name: "test-srv"}, nil)
	require.NoError(t, registerTestTools(server, progressTool{}))

	cli := sdkmcp.NewClient(
		&sdkmcp.Implementation{Name: "test-cli"},
		&sdkmcp.ClientOptions{
			ProgressNotificationHandler: func(_ context.Context, req *sdkmcp.ProgressNotificationClientRequest) {
				mu.Lock()
				progress = append(progress, *req.Params)
				mu.Unlock()
			},
		},
	)

	srvT, cliT := sdkmcp.NewInMemoryTransports()
	srvSession, err := server.Connect(ctx, srvT, nil)
	require.NoError(t, err)
	defer srvSession.Close()

	cliSession, err := cli.Connect(ctx, cliT, nil)
	require.NoError(t, err)
	defer cliSession.Close()

	params := &sdkmcp.CallToolParams{Name: "progress_demo"}
	params.SetProgressToken("p1")
	res, err := cliSession.CallTool(ctx, params)
	require.NoError(t, err)
	assert.False(t, res.IsError, "tool result: %#v", res)
	_, err = cliSession.CallTool(ctx, &sdkmcp.CallToolParams{Name: "progress_demo"})
	require.NoError(t, err)

	// Closing the sessions flushes queued SDK notifications.
	require.NoError(t, cliSession.Close())
	require.NoError(t, srvSession.Wait())

	mu.Lock()
	defer mu.Unlock()
	assert.Len(t, progress, 3, "only the call that supplied a token receives notifications")
}
