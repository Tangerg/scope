package mcp_test

import (
	"context"
	"encoding/json"
	"sync"
	"testing"

	sdkmcp "github.com/Tangerg/go-sdk/mcp"

	"github.com/Tangerg/scope/core/tool"
	"github.com/Tangerg/scope/jsonschema"
)

type progressTool struct{}

func (progressTool) Definition() tool.Definition {
	return tool.Definition{
		Name:        "progress_demo",
		Description: "Reports progress + log lines",
		InputSchema: jsonschema.MustParse(json.RawMessage(`{"type":"object","properties":{},"additionalProperties":false}`)),
	}
}

func (progressTool) Call(ctx context.Context, _ tool.Invocation) (tool.Result, error) {
	for i := range 3 {
		if err := tool.ReportProgress(ctx, tool.Progress{Completed: float64(i + 1), Total: 3, Message: "step"}); err != nil {
			return tool.Result{}, err
		}
	}
	return tool.Result{Output: tool.NewTextOutput("ok")}, nil
}

func TestServedToolReportsProgressToTheRequestingClient(t *testing.T) {
	ctx := t.Context()

	var mu sync.Mutex
	var progress []sdkmcp.ProgressNotificationParams

	server := sdkmcp.NewServer(&sdkmcp.Implementation{Name: "test-srv"}, nil)
	if err := registerTestTools(server, progressTool{}); err != nil {
		t.Fatal(err)
	}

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
	if err != nil {
		t.Fatal(err)
	}
	defer srvSession.Close()

	cliSession, err := cli.Connect(ctx, cliT, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer cliSession.Close()

	params := &sdkmcp.CallToolParams{Name: "progress_demo"}
	params.SetProgressToken("p1")
	res, err := cliSession.CallTool(ctx, params)
	if err != nil {
		t.Fatal(err)
	}
	if res.IsError {
		t.Errorf("call failed: %+v", res)
	}
	if _, err = cliSession.CallTool(ctx, &sdkmcp.CallToolParams{Name: "progress_demo"}); err != nil {
		t.Fatal(err)
	}

	// Closing the sessions flushes queued SDK notifications.
	if err = cliSession.Close(); err != nil {
		t.Fatal(err)
	}
	if err = srvSession.Wait(); err != nil {
		t.Fatal(err)
	}

	mu.Lock()
	defer mu.Unlock()
	if len(progress) != 3 {
		t.Errorf("got %d progress notifications, want the 3 of the call with a token", len(progress))
	}
}
