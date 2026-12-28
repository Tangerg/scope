package shell

import (
	"testing"

	"github.com/Tangerg/scope/core/tool"
)

func mustLocalExecutor(t testing.TB, config LocalExecutorConfig) *LocalExecutor {
	t.Helper()
	executor, err := NewLocalExecutor(config)
	if err != nil {
		t.Fatalf("NewLocalExecutor: %v", err)
	}
	return executor
}

func mustTool(t testing.TB, executor Executor) tool.Tool {
	t.Helper()
	shellTool, err := NewTool(Config{Executor: executor})
	if err != nil {
		t.Fatalf("NewTool: %v", err)
	}
	return shellTool
}
