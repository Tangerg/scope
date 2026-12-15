package fs

import (
	"crypto/sha256"
	"errors"
	"os"
	"strings"
	"testing"
)

func TestReadAndEditRejectTheSameInvalidSourceWithoutMutation(t *testing.T) {
	const longPrefixBytes = 16 << 10
	for _, source := range []string{"old\xff\n", "old" + strings.Repeat("a", longPrefixBytes) + "\x00\n"} {
		root := t.TempDir()
		path := writeTemp(t, root, "source.txt", source)
		executor := mustLocalExecutor(t, root)
		if _, err := executor.Read(t.Context(), ReadInput{Path: path}); !errors.Is(err, ErrBinaryFile) {
			t.Fatalf("Read invalid source = %v", err)
		}
		if _, err := executor.Edit(t.Context(), EditRequest{Path: path, OldString: "old", NewString: "new"}); !errors.Is(err, ErrBinaryFile) || !errors.Is(err, ErrMutationRejected) {
			t.Fatalf("Edit invalid source = %v", err)
		}
		if actual, err := os.ReadFile(path); err != nil || string(actual) != source {
			t.Fatalf("rejected edit changed source: %q, %v", actual, err)
		}
	}
}

func TestWriteAndEditRejectBinaryTextBeforeMutation(t *testing.T) {
	for _, candidate := range []string{"\xff", "abc\x00def"} {
		for _, operation := range []string{"write", "edit"} {
			t.Run(operation, func(t *testing.T) {
				const original = "original"
				root := t.TempDir()
				path := writeTemp(t, root, "source.txt", original)
				executor := mustLocalExecutor(t, root)
				var err error
				if operation == "write" {
					_, err = executor.Write(t.Context(), WriteRequest{Path: path, Content: candidate})
				} else {
					_, err = executor.Edit(t.Context(), EditRequest{Path: path, OldString: original, NewString: candidate})
				}
				if !errors.Is(err, ErrBinaryFile) || !errors.Is(err, ErrMutationRejected) {
					t.Fatalf("binary candidate %q = %v", candidate, err)
				}
				if actual, err := os.ReadFile(path); err != nil || string(actual) != original {
					t.Fatalf("rejected mutation changed source: %q, %v", actual, err)
				}
			})
		}
	}
}

func TestReadIdentifiesCompleteSourceBehindLineWindow(t *testing.T) {
	root := t.TempDir()
	const raw = "\xef\xbb\xbffirst\r\nsecond\r\nthird"
	path := writeTemp(t, root, "sample", raw)
	got, err := mustLocalExecutor(t, root).Read(t.Context(), ReadInput{Path: path, Offset: 1, MaxLines: 1})
	if err != nil || got.Content != "second" || got.SourceSHA256 != sha256.Sum256([]byte(raw)) {
		t.Fatalf("read window = %+v, %v", got, err)
	}
}
