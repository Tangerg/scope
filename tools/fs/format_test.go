package fs

import (
	"os"
	"path/filepath"
	"testing"
)

func TestTextFormatRoundtrip(t *testing.T) {
	cases := []struct {
		name  string
		input []byte
		want  textFormat
	}{
		{"plain", []byte("a\nb\n"), textFormat{}},
		{"crlf only", []byte("a\r\nb\r\n"), textFormat{crlf: true}},
		{"bom only", []byte("\xEF\xBB\xBFa\nb\n"), textFormat{bom: true}},
		{"bom + crlf", []byte("\xEF\xBB\xBFa\r\nb\r\n"), textFormat{bom: true, crlf: true}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			format := detectTextFormat(tc.input)
			if format != tc.want {
				t.Errorf("detectTextFormat(%q) = %+v, want %+v", tc.input, format, tc.want)
			}
			text := format.normalize(tc.input)
			if text != "a\nb\n" {
				t.Errorf("normalize(%q) = %q, want %q", tc.input, text, "a\nb\n")
			}
			if got := format.restore(text); string(got) != string(tc.input) {
				t.Errorf("restore(%q) = %q, want %q", text, got, tc.input)
			}
		})
	}
}

func TestAtomicWriteFile_WritesAndPreservesMode(t *testing.T) {
	dir := t.TempDir()
	root, err := os.OpenRoot(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer root.Close()
	const relativePath = "file.txt"
	path := filepath.Join(dir, relativePath)
	if writeErr := atomicWriteRootFile(root, relativePath, []byte("hello"), new(os.FileMode(0o600))); writeErr != nil {
		t.Fatalf("atomicWriteRootFile: %v", writeErr)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("ReadFile: %v", err)
	}
	if string(data) != "hello" {
		t.Errorf("content = %q, want %q", data, "hello")
	}
	info, err := os.Stat(path)
	if err != nil {
		t.Fatalf("Stat: %v", err)
	}
	if got := info.Mode().Perm(); got != 0o600 {
		t.Errorf("mode = %o, want %o", got, 0o600)
	}
	if entries, err := os.ReadDir(dir); err != nil || len(entries) != 1 {
		t.Fatalf("directory kept a temporary file: %v, %v", entries, err)
	}
}
