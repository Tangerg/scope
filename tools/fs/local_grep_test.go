package fs

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	toolcontract "github.com/Tangerg/scope/core/tool"
)

func TestGrepMatchesTheTextReadReports(t *testing.T) {
	for _, test := range []struct {
		name, text string
		in         GrepRequest
		want       []string
	}{
		{"no final break", "one\nneedle", GrepRequest{Pattern: "needle$"}, []string{"2 match needle"}},
		{"CRLF", "one;\r\ntwo\r\n", GrepRequest{Pattern: ";$"}, []string{"1 match one;"}},
		{"BOM", utf8BOM + "first\nsecond\n", GrepRequest{Pattern: "^first"}, []string{"1 match first"}},
		{"bare carriage return", "needle\r", GrepRequest{Pattern: "needle"}, []string{"1 match needle\r"}},
		{"carriage return before CRLF", "needle\r\r\n", GrepRequest{Pattern: "needle"}, []string{"1 match needle\r"}},
		{"empty lines", "\n\nx\n\n", GrepRequest{Pattern: "^$"}, []string{"1 match ", "2 match ", "4 match "}},
		{"final break opens no line", "x\n", GrepRequest{Pattern: "^$"}, nil},
		{"empty file", "", GrepRequest{Pattern: "^$"}, nil},
		{"several matches on one line", "a a a\nb\na\n", GrepRequest{Pattern: "a"}, []string{"1 match a a a", "3 match a"}},
		{"case", "Needle\n", GrepRequest{Pattern: "nEEDLE", IgnoreCase: true}, []string{"1 match Needle"}},
		{"classes stop at a break", "foo\n\nfoo  \n", GrepRequest{Pattern: `foo\W*foo|foo\s+$|foo[^x]+foo`}, []string{"3 match foo  "}},
		{"inline dot flag stops at a break", "a\nb\n", GrepRequest{Pattern: "(?s)a.b"}, nil},
		{"text anchors are line anchors", "b\na\na\n", GrepRequest{Pattern: `\Aa\z`}, []string{"2 match a", "3 match a"}},
		{"multiline block", "{\n a\n}\nmid\n{\n b\n}\n", GrepRequest{Pattern: `\{.*?\}`, Multiline: true}, []string{"1 match {\n a\n}", "5 match {\n b\n}"}},
		{"multiline match ending in a break", "a\nb\nc\n", GrepRequest{Pattern: `a\n`, Multiline: true}, []string{"1 match a"}},
		{
			"shared context is reported once", "1\nx\n3\nx\n5\n6\n7\nx\n", GrepRequest{Pattern: "x", BeforeContextLines: 1, AfterContextLines: 1},
			[]string{"1 context 1", "2 match x", "3 context 3", "4 match x", "5 context 5", "7 context 7", "8 match x"},
		},
		{
			"context around a block", "0\n{\n}\n3\n4\n", GrepRequest{Pattern: `\{.\}`, Multiline: true, BeforeContextLines: 1, AfterContextLines: 1},
			[]string{"1 context 0", "2 match {\n}", "4 context 3"},
		},
	} {
		t.Run(test.name, func(t *testing.T) {
			directory := t.TempDir()
			writeTemp(t, directory, "source.txt", test.text)
			response, err := mustLocalExecutor(t, directory).Grep(t.Context(), test.in)
			if err != nil {
				t.Fatal(err)
			}
			var got []string
			for _, line := range response.Lines {
				got = append(got, fmt.Sprintf("%d %s %s", line.Line, line.Kind, line.Content.Bytes()))
			}
			if !slices.Equal(got, test.want) || response.Truncated {
				t.Fatalf("lines = %q, truncated = %v; want %q", got, response.Truncated, test.want)
			}
		})
	}
}

func TestGrepRejectsAPatternTheModelCanCorrect(t *testing.T) {
	executor := mustLocalExecutor(t, t.TempDir())
	for _, pattern := range []string{"(", `a\nb`, "a\nb", `x{2000}`} {
		request := GrepRequest{Pattern: pattern}
		if _, rejected := toolcontract.ClassifyInputRejection(request.Validate()); !rejected {
			t.Errorf("Validate(%q) did not reject the input", pattern)
		}
		if _, err := executor.Grep(t.Context(), request); !errors.Is(err, ErrInvalidInput) {
			t.Errorf("Grep(%q) = %v, want ErrInvalidInput", pattern, err)
		}
	}
}

func TestGrepNeverHidesATextFileItCouldNotSearch(t *testing.T) {
	directory := t.TempDir()
	writeTemp(t, directory, "binary.bin", "needle\x00\n")
	writeTemp(t, directory, "huge.log", strings.Repeat("needle line\n", maximumGrepFileBytes/12+1))
	writeTemp(t, directory, "source.txt", "needle\n")
	executor := mustLocalExecutor(t, directory)
	response, err := executor.Grep(t.Context(), GrepRequest{Pattern: "needle", OutputMode: GrepOutputFilesWithMatches})
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(response.Files, []string{"source.txt"}) || !slices.Equal(response.SkippedFiles, []string{"huge.log"}) {
		t.Fatalf("response = %+v, want source.txt searched and only huge.log named as skipped", response)
	}
	for path, want := range map[string]error{"binary.bin": ErrBinaryFile, "huge.log": ErrFileTooLarge} {
		if _, err := executor.Grep(t.Context(), GrepRequest{Pattern: "needle", Path: path}); !errors.Is(err, want) {
			t.Errorf("Grep(%s) = %v, want %v", path, err, want)
		}
	}
}

func TestGrepFillsItsResponseInWalkOrder(t *testing.T) {
	const files = 2*grepBatchFiles + 7
	directory := t.TempDir()
	want := make([]string, files)
	for index := range want {
		want[index] = fmt.Sprintf("%04d.txt", index)
		writeTemp(t, directory, want[index], "needle\n")
	}
	executor := mustLocalExecutor(t, directory)
	for _, limit := range []int{1, grepBatchFiles, grepBatchFiles + 1, files - 1, files} {
		request := GrepRequest{Pattern: "needle", OutputMode: GrepOutputFilesWithMatches, MaxResults: limit}
		response, err := executor.Grep(t.Context(), request)
		if err != nil {
			t.Fatal(err)
		}
		if !slices.Equal(response.Files, want[:limit]) || response.Truncated != (limit < files) {
			t.Fatalf("limit %d returned %d files, truncated = %v", limit, len(response.Files), response.Truncated)
		}
	}
}

func TestGrepSelectsVisibleRegularFiles(t *testing.T) {
	directory, outside := t.TempDir(), t.TempDir()
	writeTemp(t, outside, "secret.go", "needle\n")
	for _, name := range []string{"a.go", "b.ts", "nested/c.go", ".hidden.go", ".git/d.go"} {
		writeTemp(t, directory, name, "needle\n")
	}
	writeTemp(t, directory, ".gitignore", "a.go\n")
	for _, link := range []struct{ target, name string }{{outside, "linked"}, {filepath.Join(outside, "secret.go"), "secret.go"}, {"a.go", "alias.go"}} {
		if err := os.Symlink(link.target, filepath.Join(directory, link.name)); err != nil {
			t.Skip(err)
		}
	}
	executor := mustLocalExecutor(t, directory)
	for glob, want := range map[string][]string{
		"": {"a.go", "b.ts", "nested/c.go"}, "*.go": {"a.go", "nested/c.go"}, "*.{go,ts}": {"a.go", "b.ts", "nested/c.go"}, "nested/*": {"nested/c.go"},
	} {
		response, err := executor.Grep(t.Context(), GrepRequest{Pattern: "needle", FileGlob: glob, OutputMode: GrepOutputFilesWithMatches})
		if err != nil || !slices.Equal(response.Files, want) {
			t.Errorf("glob %q = %v, %v; want %v", glob, response.Files, err, want)
		}
	}
}

func TestGrepReportsCancellationInsteadOfAPartialResponse(t *testing.T) {
	directory := t.TempDir()
	writeTemp(t, directory, "source.txt", "needle\n")
	executor := mustLocalExecutor(t, directory)
	ctx, cancel := context.WithCancelCause(t.Context())
	cancel(errors.New("host stopped the search"))
	for _, path := range []string{"", "source.txt"} {
		response, err := executor.Grep(ctx, GrepRequest{Pattern: "needle", Path: path})
		if !errors.Is(err, context.Canceled) || response.Lines != nil {
			t.Errorf("canceled Grep(%q) = %+v, %v", path, response, err)
		}
	}
}

func BenchmarkGrepDirectory(b *testing.B) {
	directory := b.TempDir()
	text := []byte(strings.Repeat("func example(ctx context.Context) error { return nil }\n", 100))
	for index := range 1000 {
		path := filepath.Join(directory, fmt.Sprintf("package%02d", index%40), fmt.Sprintf("file%04d.go", index))
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			b.Fatal(err)
		}
		if err := os.WriteFile(path, text, 0o600); err != nil {
			b.Fatal(err)
		}
	}
	root, err := os.OpenRoot(directory)
	if err != nil {
		b.Fatal(err)
	}
	defer root.Close()
	executor, err := NewLocalExecutor(root)
	if err != nil {
		b.Fatal(err)
	}
	defer executor.Close()
	b.ReportAllocs()
	for b.Loop() {
		if _, err := executor.Grep(b.Context(), GrepRequest{Pattern: `func \w+Missing\(`, FileGlob: "*.go"}); err != nil {
			b.Fatal(err)
		}
	}
}
