package fs

import (
	"os"
	"path/filepath"
	"testing"
)

func TestRestoreFormat_Roundtrip(t *testing.T) {
	cases := []struct {
		name    string
		input   []byte
		hadBOM  bool
		hadCRLF bool
	}{
		{"plain", []byte("a\nb\n"), false, false},
		{"crlf only", []byte("a\r\nb\r\n"), false, true},
		{"bom only", []byte("\xEF\xBB\xBFa\nb\n"), true, false},
		{"bom + crlf", []byte("\xEF\xBB\xBFa\r\nb\r\n"), true, true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			text, hadBOM, hadCRLF := normalizeText(tc.input)
			if text != "a\nb\n" {
				t.Errorf("normalized text = %q, want %q", text, "a\nb\n")
			}
			if hadBOM != tc.hadBOM || hadCRLF != tc.hadCRLF {
				t.Errorf("flags: hadBOM=%v hadCRLF=%v; want hadBOM=%v hadCRLF=%v",
					hadBOM, hadCRLF, tc.hadBOM, tc.hadCRLF)
			}
			got := restoreFormat(text, hadBOM, hadCRLF)
			if string(got) != string(tc.input) {
				t.Errorf("restore = %q, want %q", got, tc.input)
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
