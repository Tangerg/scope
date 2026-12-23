package fs

import (
	"context"
	jsonv2 "encoding/json/v2"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	toolcontract "github.com/Tangerg/scope/core/tool"
)

type typedNilBackend struct{}

func (*typedNilBackend) Read(context.Context, ReadInput) (ReadOutput, error) {
	panic("typed nil backend was used")
}

func (*typedNilBackend) Write(context.Context, WriteRequest) (WriteResponse, error) {
	panic("typed nil backend was used")
}

func (*typedNilBackend) Edit(context.Context, EditRequest) (EditResponse, error) {
	panic("typed nil backend was used")
}

func (*typedNilBackend) ApplyPatch(context.Context, ApplyPatchRequest) (ApplyPatchResponse, error) {
	panic("typed nil backend was used")
}

func (*typedNilBackend) Glob(context.Context, GlobRequest) (GlobResponse, error) {
	panic("typed nil backend was used")
}

func (*typedNilBackend) Grep(context.Context, GrepRequest) (GrepResponse, error) {
	panic("typed nil backend was used")
}

func TestToolConstructorsRejectTypedNilExecutor(t *testing.T) {
	var backend *typedNilBackend
	for name, construct := range map[string]func() error{
		"read": func() error {
			_, err := NewReadTool(backend)
			return err
		},
		"write": func() error {
			_, err := NewWriteTool(backend)
			return err
		},
		"edit": func() error {
			_, err := NewEditTool(backend)
			return err
		},
		"apply_patch": func() error {
			_, err := NewApplyPatchTool(backend)
			return err
		},
		"glob": func() error {
			_, err := NewGlobTool(backend)
			return err
		},
		"grep": func() error {
			_, err := NewGrepTool(backend)
			return err
		},
	} {
		if err := construct(); !errors.Is(err, ErrNilExecutor) {
			t.Errorf("%s constructor error = %v, want ErrNilExecutor", name, err)
		}
	}
}

func TestToolContractsRejectArgumentsOutsideTheirSchema(t *testing.T) {
	for _, candidate := range []struct {
		name    string
		tool    toolcontract.Tool
		invalid string
	}{
		{"read", mustReadTool(t, mustLocalExecutor(t, ".")), `{"path":"a.txt","unknown":true}`},
		{"write", mustWriteTool(t, mustLocalExecutor(t, ".")), `{"path":"a.txt","content":"x","unknown":true}`},
		{"edit", mustEditTool(t, mustLocalExecutor(t, ".")), `{"path":"a.txt","old_string":"a","new_string":"b","unknown":true}`},
		{"apply_patch", mustApplyPatchTool(t, mustLocalExecutor(t, ".")), `{"patch":"x","unknown":true}`},
		{"glob", mustGlobTool(t, mustLocalExecutor(t, ".")), `{"pattern":"**/*","max_results":1001}`},
		{"grep", mustGrepTool(t, mustLocalExecutor(t, ".")), `{"pattern":"x","unknown":1}`},
	} {
		t.Run(candidate.name, func(t *testing.T) {
			for _, arguments := range []string{candidate.invalid, `{not json`} {
				if _, err := invokeTestTool(t.Context(), candidate.tool, arguments); err == nil {
					t.Fatalf("accepted arguments outside the schema: %s", arguments)
				}
			}
		})
	}
}

func TestGrepContractRejectsAmbiguousPagingAndContextFields(t *testing.T) {
	grep := mustGrepTool(t, mustLocalExecutor(t, "."))
	for _, arguments := range []string{
		`{"pattern":"x","glob":"**/*.go"}`,
		`{"pattern":"x","type":"go"}`,
		`{"pattern":"x","context":2}`,
		`{"pattern":"x","before_context":2}`,
		`{"pattern":"x","after_context":2}`,
		`{"pattern":"x","output_mode":"paths"}`,
		`{"pattern":"x","before_context_lines":21}`,
	} {
		if _, err := invokeTestTool(t.Context(), grep, arguments); err == nil {
			t.Fatalf("grep accepted invalid arguments: %s", arguments)
		}
	}
}

func TestReadTool_OneBasedStartLineTranslation(t *testing.T) {
	dir := t.TempDir()
	path := writeTemp(t, dir, "a.txt", "line1\nline2\nline3\nline4\n")

	tool := mustReadTool(t, mustLocalExecutor(t, dir))

	output, err := invokeTestTool(t.Context(), tool, `{"path":"`+path+`","start_line":2,"max_lines":2}`)
	if err != nil {
		t.Fatalf("Call: %v", err)
	}
	var resp ReadResponse
	if err = jsonv2.Unmarshal(output.Details, &resp); err != nil {
		t.Fatalf("Unmarshal: %v body=%s", err, output.Details)
	}
	if resp.Content != "line2\nline3" {
		t.Errorf("Content = %q, want %q", resp.Content, "line2\nline3")
	}
	if resp.StartLine != 2 {
		t.Errorf("StartLine = %d, want 2 (1-based)", resp.StartLine)
	}
	if resp.EndLine != 3 {
		t.Errorf("EndLine = %d, want 3 (1-based inclusive)", resp.EndLine)
	}
	output, err = invokeTestTool(t.Context(), tool, `{"path":"`+path+`","max_lines":1}`)
	if err != nil {
		t.Fatalf("Call: %v", err)
	}
	if err = jsonv2.Unmarshal(output.Details, &resp); err != nil || resp.StartLine != 1 {
		t.Fatalf("StartLine = %d, %v; want 1 when start_line is omitted", resp.StartLine, err)
	}
}

func TestReadTool_RejectsUnknownPagingArguments(t *testing.T) {
	for _, arguments := range []string{
		`{"path":"a.txt","offset":1}`,
		`{"path":"a.txt","limit":20}`,
		`{"path":"a.txt","start_line":0}`,
	} {
		if _, err := invokeTestTool(t.Context(), mustReadTool(t, mustLocalExecutor(t, ".")), arguments); err == nil {
			t.Fatalf("read accepted ambiguous paging arguments: %s", arguments)
		}
	}
}

func TestReadTool_EmptyPath(t *testing.T) {
	_, err := invokeTestTool(t.Context(), mustReadTool(t, mustLocalExecutor(t, ".")), `{"path":""}`)
	if err == nil {
		t.Fatal("Call with empty path: want error")
	}
}

func TestWriteTool_RoundTrip(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "x.txt")
	output, err := invokeTestTool(t.Context(), mustWriteTool(t, mustLocalExecutor(t, dir)), `{"path":"`+path+`","content":"hi"}`)
	if err != nil {
		t.Fatalf("Call: %v", err)
	}
	var resp WriteResponse
	if err := jsonv2.Unmarshal(output.Details, &resp); err != nil {
		t.Fatalf("Unmarshal: %v", err)
	}
	if resp.BytesWritten != 2 {
		t.Errorf("BytesWritten = %d, want 2", resp.BytesWritten)
	}
	got, _ := os.ReadFile(path)
	if string(got) != "hi" {
		t.Errorf("file = %q, want %q", got, "hi")
	}
}

func TestEditTool_HappyPath(t *testing.T) {
	dir := t.TempDir()
	path := writeTemp(t, dir, "a.txt", "alpha beta\n")
	output, err := invokeTestTool(t.Context(), mustEditTool(t, mustLocalExecutor(t, dir)),
		`{"path":"`+path+`","old_string":"beta","new_string":"BETA"}`)
	if err != nil {
		t.Fatalf("Call: %v", err)
	}
	var resp EditResponse
	_ = jsonv2.Unmarshal(output.Details, &resp)
	if resp.Replacements != 1 {
		t.Errorf("Replacements = %d, want 1", resp.Replacements)
	}
	got, _ := os.ReadFile(path)
	if string(got) != "alpha BETA\n" {
		t.Errorf("file = %q", got)
	}
}

func TestApplyPatchTool_HappyPath(t *testing.T) {
	dir := t.TempDir()
	path := writeTemp(t, dir, "a.txt", "alpha\nbeta\n")
	patch := `--- ` + path + `
+++ ` + path + `
@@ -1,2 +1,2 @@
 alpha
-beta
+BETA
`
	output, err := invokeTestTool(t.Context(), mustApplyPatchTool(t, mustLocalExecutor(t, dir)), string(mustJSON(t, ApplyPatchRequest{Patch: patch})))
	if err != nil {
		t.Fatalf("Call: %v", err)
	}
	var resp ApplyPatchResponse
	if err := jsonv2.Unmarshal(output.Details, &resp); err != nil {
		t.Fatalf("Unmarshal: %v", err)
	}
	if resp.Hunks != 1 || len(resp.Files) != 1 || resp.Files[0].Path != "a.txt" {
		t.Fatalf("response = %+v, want one root-relative file and hunk", resp)
	}
	got, _ := os.ReadFile(path)
	if string(got) != "alpha\nBETA\n" {
		t.Errorf("file = %q", got)
	}
}

func TestGrepTool_ContentMode(t *testing.T) {
	dir := t.TempDir()
	writeTemp(t, dir, "a.txt", "foo bar\n")
	output, err := invokeTestTool(t.Context(), mustGrepTool(t, mustLocalExecutor(t, dir)), `{"pattern":"foo"}`)
	if err != nil {
		t.Fatalf("Call: %v", err)
	}
	var resp GrepResponse
	if err := jsonv2.Unmarshal(output.Details, &resp); err != nil {
		t.Fatalf("Unmarshal: %v body=%s", err, output.Details)
	}
	if len(resp.Lines) == 0 {
		t.Errorf("no matches in body=%s", output.Details)
	}
}

func TestGrepTool_FilesWithMatchesMode(t *testing.T) {
	dir := t.TempDir()
	writeTemp(t, dir, "a.txt", "foo\n")
	writeTemp(t, dir, "b.txt", "bar\n")
	output, err := invokeTestTool(t.Context(), mustGrepTool(t, mustLocalExecutor(t, dir)),
		`{"pattern":"foo","output_mode":"files_with_matches"}`)
	if err != nil {
		t.Fatalf("Call: %v", err)
	}
	var resp GrepResponse
	if err := jsonv2.Unmarshal(output.Details, &resp); err != nil {
		t.Fatalf("Unmarshal: %v body=%s", err, output.Details)
	}
	if len(resp.Files) == 0 {
		t.Errorf("expected files populated; body=%s", output.Details)
	}
	if len(resp.Lines) != 0 {
		t.Errorf("lines must be empty in files mode: %v", resp.Lines)
	}

	if strings.Contains(string(output.Details), `"lines"`) {
		t.Errorf("body should omit lines in files mode; got %s", output.Details)
	}
}

func mustJSON(t *testing.T, v any) []byte {
	t.Helper()
	b, err := jsonv2.Marshal(v)
	if err != nil {
		t.Fatalf("Marshal: %v", err)
	}
	return b
}

type refusingReader struct{ refusal error }

func (r refusingReader) Read(context.Context, ReadInput) (ReadOutput, error) {
	return ReadOutput{}, r.refusal
}

func TestReadToolKeepsTheFailureItsBackendEstablished(t *testing.T) {
	refusal, err := toolcontract.NewFailure(toolcontract.FailureConfig{
		Kind: toolcontract.FailureKindRejected, Cause: os.ErrNotExist, Output: toolcontract.NewTextOutput("retired by its owner"),
	})
	if err != nil {
		t.Fatal(err)
	}
	_, err = invokeTestTool(t.Context(), mustReadTool(t, refusingReader{refusal: refusal}), `{"path":"file.txt"}`)
	if failure, definite := toolcontract.ClassifyFailure(err); !definite || failure != refusal {
		t.Fatalf("backend failure was replaced: %v", err)
	}
}
