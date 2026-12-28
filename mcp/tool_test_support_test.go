package mcp_test

import (
	"context"

	"github.com/Tangerg/scope/core/tool"
)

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
