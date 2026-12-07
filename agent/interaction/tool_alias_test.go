package interaction

import (
	"context"
	"errors"
	"testing"

	"github.com/Tangerg/scope/agent/internal/conformancetest"
	"github.com/Tangerg/scope/agent/run"
	"github.com/Tangerg/scope/core/chat"
	"github.com/Tangerg/scope/core/tool"
)

func TestModelAliasBindsOneExactToolIdentity(t *testing.T) {
	calls := 0
	write := scriptTool{name: "report.write", direct: true, invoke: func(_ context.Context, input tool.Invocation) (tool.Result, error) {
		calls++
		return tool.Result{Output: tool.NewTextOutput(input.Definition().Name)}, nil
	}}
	conflict := ToolSetConfig{Entries: []ToolEntry{{Tool: write}, {Tool: scriptTool{name: "report/write"}, Loading: chat.ToolLoadingDeferred}}}
	if set, err := NewToolSet(conflict); !errors.Is(err, ErrInvalidToolSet) || set.Valid() {
		t.Fatal("visible and deferred tools acquired the same model alias", err)
	}

	runtime := conformancetest.Runtime(t, run.Config{})
	names := []string{"report.write", "unseen", "report_write"}
	proposals := 0
	model := chat.ModelFunc(func(_ context.Context, request *chat.Request) (*chat.Response, error) {
		if len(request.Tools) != 2 || request.Tools[0].Name != "other" || request.Tools[1].Name != "report_write" {
			return nil, errors.New("model did not receive the configured aliases in order")
		}
		if proposals > 0 {
			parts := request.Messages[len(request.Messages)-1].Parts
			if len(parts) != 1 || parts[0].ToolResult == nil || !parts[0].ToolResult.IsError || parts[0].ToolResult.Name != names[proposals-1] || calls != 0 {
				return nil, errors.New("unadvertised name did not receive a rejection before execution")
			}
		}
		if proposals == len(names) {
			return nil, errors.New("bound alias did not complete directly")
		}
		call := requested(names[proposals], names[proposals])
		proposals++
		return callResponse(call), nil
	})
	program := compileTest(t, runtime, Config{Tools: toolSetTest(t, scriptTool{name: "other"}, write), Model: CallModel(model)})
	output := awaitOutput(t, startInteraction(t, runtime, program))
	if proposals != len(names) || calls != 1 || len(output.DirectToolResults) != 1 || output.DirectToolResults[0].Name != "report_write" {
		t.Fatalf("proposals=%d calls=%d output=%+v", proposals, calls, output)
	}
	if identity, _ := output.DirectToolResults[0].Output.Text(); identity != "report.write" {
		t.Fatalf("dispatched to %q", identity)
	}
}
