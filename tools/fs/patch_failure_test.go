package fs

import (
	"context"
	jsonv2 "encoding/json/v2"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"strings"
	"testing"

	"github.com/Tangerg/scope/core/tool"
)

func TestApplyPatchRejectsAncestorEndpointsBeforeMutation(t *testing.T) {
	for _, paths := range [][2]string{{"parent", "parent/child"}, {"parent/child", "parent"}} {
		root := t.TempDir()
		patch := ""
		for _, path := range paths {
			patch += "--- /dev/null\n+++ " + path + "\n@@ -0,0 +1 @@\n+created\n"
		}
		out, err := mustLocalExecutor(t, root).ApplyPatch(t.Context(), ApplyPatchRequest{Patch: patch})
		if err == nil || len(out.Files) != 0 {
			t.Fatalf("ancestor conflict returned %#v, %v", out, err)
		}
		entries, err := os.ReadDir(root)
		if err != nil || len(entries) != 0 {
			t.Fatalf("rejected patch changed filesystem: %v, %v", entries, err)
		}
	}
}

func readOnlyPatchDirectory(t *testing.T, root string) string {
	t.Helper()
	if runtime.GOOS == "windows" || os.Geteuid() == 0 {
		t.Skip("requires directory permission enforcement")
	}
	dir := filepath.Join(root, "locked")
	if err := os.Mkdir(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	writeTemp(t, dir, "original", "old\n")
	if err := os.Chmod(dir, 0o500); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := os.Chmod(dir, 0o700); err != nil {
			t.Error(err)
		}
	})
	return dir
}

func TestApplyPatchCommitFailurePreservesAcknowledgedChanges(t *testing.T) {
	for _, asTool := range []bool{false, true} {
		root := t.TempDir()
		readOnlyPatchDirectory(t, root)
		executor := mustLocalExecutor(t, root)
		request := ApplyPatchRequest{Patch: "--- /dev/null\n+++ created\n@@ -0,0 +1 @@\n+first\n" +
			"--- locked/original\n+++ locked/original\n@@ -1 +1 @@\n-old\n+new\n"}
		var out ApplyPatchResponse
		var err error
		if asTool {
			executable, constructorErr := NewApplyPatchTool(executor)
			if constructorErr != nil {
				t.Fatal(constructorErr)
			}
			arguments, encodeErr := jsonv2.Marshal(request)
			if encodeErr != nil {
				t.Fatal(encodeErr)
			}
			_, err = invokeTestTool(t.Context(), executable, string(arguments))
			callErr, found := errors.AsType[*tool.CallError](err)
			if !found {
				t.Fatalf("tool error lost its evidence: %v", err)
			}
			if _, definite := tool.ClassifyFailure(err); definite {
				t.Fatalf("commit error became a definite failure: %v", err)
			}
			if decodeErr := jsonv2.Unmarshal(callErr.Evidence().Details, &out); decodeErr != nil {
				t.Fatal(decodeErr)
			}
			text, _ := callErr.Evidence().Text()
			if !strings.Contains(text, `"path":"created"`) {
				t.Fatalf("execution evidence lost acknowledged files: %s", text)
			}
		} else {
			out, err = executor.ApplyPatch(t.Context(), request)
		}
		if !errors.Is(err, os.ErrPermission) {
			t.Fatalf("commit failure = %v, want permission error", err)
		}
		want := ApplyPatchResponse{Files: []PatchFileResponse{{Path: "created", Hunks: 1, Created: true}}, Hunks: 1}
		if !reflect.DeepEqual(out, want) {
			t.Fatalf("partial outcome = %#v, want %#v", out, want)
		}
		if content, readErr := os.ReadFile(filepath.Join(root, "created")); readErr != nil || string(content) != "first\n" {
			t.Fatalf("acknowledged file = %q, %v", content, readErr)
		}
		if content, readErr := os.ReadFile(filepath.Join(root, "locked/original")); readErr != nil || string(content) != "old\n" {
			t.Fatalf("uncommitted file = %q, %v", content, readErr)
		}
	}
}

// A plain text hunk can carry a NUL or invalid UTF-8, which is a different fact
// from a binary diff. Every patch shape must reject such a candidate before any
// file commits, matching Write and Edit, so a text file never receives binary
// content.
func TestApplyPatchRejectsBinaryTextHunksBeforeMutation(t *testing.T) {
	for _, test := range []struct {
		name      string
		setup     func(t *testing.T, root string)
		patch     string
		unchanged []patchPathExpectation
	}{
		{
			name:      "create",
			patch:     "--- /dev/null\n+++ created\n@@ -0,0 +1 @@\n+hello\x00world\n",
			unchanged: []patchPathExpectation{{path: "created"}},
		},
		{
			name:      "modify",
			setup:     func(t *testing.T, root string) { writeTemp(t, root, "existing", "old\n") },
			patch:     "--- existing\n+++ existing\n@@ -1 +1 @@\n-old\n+new\x00line\n",
			unchanged: []patchPathExpectation{{path: "existing", content: new("old\n")}},
		},
		{
			name:      "rename",
			setup:     func(t *testing.T, root string) { writeTemp(t, root, "src.txt", "old\n") },
			patch:     movePatch("src.txt", "dst.txt", "@@ -1 +1 @@\n-old\n+new\x00line\n"),
			unchanged: []patchPathExpectation{{path: "src.txt", content: new("old\n")}, {path: "dst.txt"}},
		},
		{
			name: "multi-file last illegal",
			patch: "--- /dev/null\n+++ clean\n@@ -0,0 +1 @@\n+legal\n" +
				"--- /dev/null\n+++ newdir/dirty\n@@ -0,0 +1 @@\n+bad\x00content\n",
			unchanged: []patchPathExpectation{{path: "clean"}, {path: "newdir"}},
		},
		{
			name: "multi-file last invalid UTF-8",
			patch: "--- /dev/null\n+++ first.txt\n@@ -0,0 +1 @@\n+legal\n" +
				"--- /dev/null\n+++ second.txt\n@@ -0,0 +1 @@\n+bad\xff\n",
			unchanged: []patchPathExpectation{{path: "first.txt"}, {path: "second.txt"}},
		},
	} {
		t.Run(test.name, func(t *testing.T) {
			root := t.TempDir()
			if test.setup != nil {
				test.setup(t, root)
			}
			out, err := mustLocalExecutor(t, root).ApplyPatch(t.Context(), ApplyPatchRequest{Patch: test.patch})
			if !errors.Is(err, ErrBinaryFile) || !errors.Is(err, ErrMutationRejected) || len(out.Files) != 0 {
				t.Fatalf("binary hunk = %#v, %v; want ErrMutationRejected wrapping ErrBinaryFile", out, err)
			}
			for _, expected := range test.unchanged {
				expected.assertUnchanged(t, root)
			}
		})
	}
}

type patchPathExpectation struct {
	path    string
	content *string
}

func (p patchPathExpectation) assertUnchanged(t *testing.T, root string) {
	t.Helper()
	data, err := os.ReadFile(filepath.Join(root, p.path))
	if p.content == nil {
		if !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("%s should be absent: %q, %v", p.path, data, err)
		}
		return
	}
	if err != nil || string(data) != *p.content {
		t.Fatalf("%s = %q, %v; want unchanged %q", p.path, data, err, *p.content)
	}
}

func TestApplyPatchInterruptedMoveReportsCreatedDestination(t *testing.T) {
	root := t.TempDir()
	readOnlyPatchDirectory(t, root)
	out, err := mustLocalExecutor(t, root).ApplyPatch(t.Context(), ApplyPatchRequest{
		Patch: movePatch("locked/original", "destination", ""),
	})
	if !errors.Is(err, os.ErrPermission) {
		t.Fatalf("source removal = %v, want permission error", err)
	}
	want := ApplyPatchResponse{Files: []PatchFileResponse{{Path: "destination", Created: true}}}
	if !reflect.DeepEqual(out, want) {
		t.Fatalf("interrupted move = %#v, want %#v", out, want)
	}
	for _, path := range []string{"locked/original", "destination"} {
		if content, readErr := os.ReadFile(filepath.Join(root, path)); readErr != nil || string(content) != "old\n" {
			t.Fatalf("%s = %q, %v", path, content, readErr)
		}
	}
}

func TestPatchPreparationDoesNotCreateDirectories(t *testing.T) {
	for _, suffix := range []string{
		"--- existing\n+++ existing\n@@ -1 +1 @@\n-stale\n+new\n",
		"--- missing\n+++ missing\n@@ -1 +1 @@\n-old\n+new\n",
		"--- /dev/null\n+++ existing\n@@ -0,0 +1 @@\n+new\n",
	} {
		root := t.TempDir()
		writeTemp(t, root, "existing", "old\n")
		out, err := mustLocalExecutor(t, root).ApplyPatch(t.Context(), ApplyPatchRequest{
			Patch: "--- /dev/null\n+++ newdir/nested/file\n@@ -0,0 +1 @@\n+first\n" + suffix,
		})
		if err == nil || len(out.Files) != 0 {
			t.Fatalf("rejected patch: %+v, %v", out, err)
		}
		entries, err := os.ReadDir(root)
		if err != nil || len(entries) != 1 || entries[0].Name() != "existing" {
			t.Fatalf("preparation mutated directory: %v, %v", entries, err)
		}
		data, err := os.ReadFile(filepath.Join(root, "existing"))
		if err != nil || string(data) != "old\n" {
			t.Fatalf("preparation mutated file: %q, %v", data, err)
		}
	}
}

func TestCanceledMutationsDoNotCreateDirectories(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	root := t.TempDir()
	executor := mustLocalExecutor(t, root)
	if _, err := executor.Write(ctx, WriteRequest{Path: "write/nested/file", Content: "new"}); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
	if _, err := executor.ApplyPatch(ctx, ApplyPatchRequest{Patch: "--- /dev/null\n+++ patch/nested/file\n@@ -0,0 +1 @@\n+new\n"}); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
	entries, err := os.ReadDir(root)
	if err != nil || len(entries) != 0 {
		t.Fatalf("canceled mutations created directories: %v, %v", entries, err)
	}
}
