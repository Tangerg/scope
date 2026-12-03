package fs

import (
	"os"
	"path/filepath"
	"testing"

	toolcontract "github.com/Tangerg/scope/core/tool"
)

func mustLocalExecutor(t testing.TB, root string) *LocalExecutor {
	t.Helper()
	root, err := filepath.Abs(root)
	if err != nil {
		t.Fatal(err)
	}
	directory, err := os.OpenRoot(root)
	if err != nil {
		t.Fatalf("OpenRoot(%q): %v", root, err)
	}
	defer directory.Close()
	executor, err := NewLocalExecutor(directory)
	if err != nil {
		t.Fatalf("NewLocalExecutor(%q): %v", root, err)
	}
	t.Cleanup(func() {
		if err := executor.Close(); err != nil {
			t.Error(err)
		}
	})
	return executor
}

func mustReadTool(t testing.TB, executor Reader) toolcontract.Tool {
	t.Helper()
	read, err := NewReadTool(executor)
	if err != nil {
		t.Fatalf("NewReadTool: %v", err)
	}
	return read
}

func mustWriteTool(t testing.TB, executor Writer) toolcontract.Tool {
	t.Helper()
	write, err := NewWriteTool(executor)
	if err != nil {
		t.Fatalf("NewWriteTool: %v", err)
	}
	return write
}

func mustEditTool(t testing.TB, executor Editor) toolcontract.Tool {
	t.Helper()
	edit, err := NewEditTool(executor)
	if err != nil {
		t.Fatalf("NewEditTool: %v", err)
	}
	return edit
}

func mustApplyPatchTool(t testing.TB, executor PatchApplier) *ApplyPatchTool {
	t.Helper()
	applyPatch, err := NewApplyPatchTool(executor)
	if err != nil {
		t.Fatalf("NewApplyPatchTool: %v", err)
	}
	return applyPatch
}

func mustGlobTool(t testing.TB, executor Globber) toolcontract.Tool {
	t.Helper()
	glob, err := NewGlobTool(executor)
	if err != nil {
		t.Fatalf("NewGlobTool: %v", err)
	}
	return glob
}

func mustGrepTool(t testing.TB, executor Grepper) toolcontract.Tool {
	t.Helper()
	grep, err := NewGrepTool(executor)
	if err != nil {
		t.Fatalf("NewGrepTool: %v", err)
	}
	return grep
}
