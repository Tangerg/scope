package fs

import (
	jsonv2 "encoding/json/v2"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	toolcontract "github.com/Tangerg/scope/core/tool"
)

func TestGlobToolReturnsBoundedWorkspaceMatches(t *testing.T) {
	root := t.TempDir()
	writeTemp(t, root, "a.go", "package a")
	writeTemp(t, root, "b.go", "package b")
	writeTemp(t, root, "ignored.txt", "text")
	executable := mustGlobTool(t, mustLocalExecutor(t, root))
	output, err := invokeTestTool(t.Context(), executable, `{"pattern":"**/*.go","max_results":1}`)
	if err != nil {
		t.Fatal(err)
	}
	var response GlobResponse
	if err := jsonv2.Unmarshal(output.Details, &response); err != nil {
		t.Fatal(err)
	}
	if len(response.Paths) != 1 || !slices.Contains([]string{"a.go", "b.go"}, response.Paths[0]) || !response.Truncated {
		t.Fatalf("bounded glob result = %#v", response)
	}
	if _, err := invokeTestTool(t.Context(), executable, `{"pattern":"**/*","path":"../"}`); !errors.Is(readFailureCause(t, err), ErrPathOutsideRoot) {
		t.Fatalf("glob outside the executor root = %v", err)
	}
}

func TestReadToolPreservesOversizedLineIdentity(t *testing.T) {
	root := t.TempDir()
	writeTemp(t, root, "large.txt", "ok\n"+strings.Repeat("x", defaultReadLineBytes+1))
	_, err := invokeTestTool(t.Context(), mustReadTool(t, mustLocalExecutor(t, root)), `{"path":"large.txt"}`)
	cause := readFailureCause(t, err)
	if !errors.Is(cause, ErrLineTooLarge) || LineNumber(cause) != 2 {
		t.Fatalf("line limit error = %v, line %d", err, LineNumber(cause))
	}
}

func readFailureCause(t *testing.T, err error) error {
	t.Helper()
	failure, found := toolcontract.ClassifyFailure(err)
	if !found || failure.Kind() != toolcontract.FailureKindFailed {
		t.Fatalf("read did not establish a definite failure: %v", err)
	}
	return failure.Cause()
}

func TestMissingFileIsAModelVisibleFailure(t *testing.T) {
	executable := mustReadTool(t, mustLocalExecutor(t, t.TempDir()))
	if executable.Definition().Effect != toolcontract.EffectSafe {
		t.Fatal("read omitted its replay guarantee")
	}
	_, err := invokeTestTool(t.Context(), executable, `{"path":"missing.txt"}`)
	failure, found := toolcontract.ClassifyFailure(err)
	if !found || failure.Kind() != toolcontract.FailureKindFailed {
		t.Fatalf("missing file left an unresolved effect: %v", err)
	}
	text, ok := failure.Output().Text()
	if !ok || text != "no such file or directory: missing.txt" {
		t.Fatalf("unsafe or absent model feedback: %q", text)
	}
}

func TestRejectedEditLeadsWithItsReason(t *testing.T) {
	root := t.TempDir()
	if err := os.WriteFile(filepath.Join(root, "a.txt"), []byte("left\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	executable := mustEditTool(t, mustLocalExecutor(t, root))
	_, err := invokeTestTool(t.Context(), executable, `{"path":"a.txt","old_string":"right","new_string":"up"}`)
	failure, found := toolcontract.ClassifyFailure(err)
	if !found {
		t.Fatalf("rejected edit left an unresolved effect: %v", err)
	}
	if text, _ := failure.Output().Text(); text != "old_string not found in a.txt; no file was changed" {
		t.Fatalf("model feedback = %q", text)
	}
	reporter, ok := toolcontract.As[MutationPathReporter](executable)
	if !ok {
		t.Fatal("edit does not report the file it changes")
	}
	if paths, err := reporter.MutationPaths([]byte(`{"path":"dir/../a.txt","old_string":"left","new_string":"up"}`)); err != nil || !slices.Equal(paths, []string{"a.txt"}) {
		t.Fatalf("MutationPaths = %v, %v", paths, err)
	}
}

func TestWriteReportsTheFileItReplaces(t *testing.T) {
	root := t.TempDir()
	executable := mustWriteTool(t, mustLocalExecutor(t, root))
	reporter, ok := toolcontract.As[MutationPathReporter](executable)
	if !ok {
		t.Fatal("write does not report the file it changes")
	}
	arguments := `{"path":"notes/../draft.txt","content":"first"}`
	paths, err := reporter.MutationPaths([]byte(arguments))
	if err != nil || !slices.Equal(paths, []string{"draft.txt"}) {
		t.Fatalf("MutationPaths = %v, %v", paths, err)
	}
	if _, err := invokeTestTool(t.Context(), executable, arguments); err != nil {
		t.Fatal(err)
	}
	if written, err := os.ReadFile(filepath.Join(root, paths[0])); err != nil || string(written) != "first" {
		t.Fatalf("reported path holds %q, %v", written, err)
	}
	for _, refused := range []string{`{"path":"draft.txt","content":"x","mode":"append"}`, `{"path":"","content":"x"}`} {
		if paths, err := reporter.MutationPaths([]byte(refused)); err == nil || paths != nil {
			t.Fatalf("MutationPaths(%s) = %v, %v; want a refusal", refused, paths, err)
		}
	}
}
