//go:build unix

package fs

import (
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestGrepPreservesCancellationDuringAnIncompleteEvent(t *testing.T) {
	directory := t.TempDir()
	if err := os.WriteFile(filepath.Join(directory, "source.txt"), []byte("needle\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	executable := blockingRipgrep(t, `IFS= read -r line || exit 0
printf '%s' '{"type":"match","data":'
: > "$0.ready"`)
	t.Setenv("PATH", filepath.Dir(executable)+string(os.PathListSeparator)+os.Getenv("PATH"))
	lifetime, stop := context.WithTimeout(t.Context(), 5*time.Second)
	defer stop()
	ctx, cancel := context.WithCancelCause(lifetime)
	defer cancel(nil)
	cause := errors.New("host stopped content search")
	executor := mustLocalExecutor(t, directory)
	finished := make(chan error, 1)
	go func() {
		_, err := executor.Grep(ctx, GrepRequest{Path: "source.txt", Pattern: "needle"})
		finished <- err
	}()
	ticker := time.NewTicker(5 * time.Millisecond)
	defer ticker.Stop()
	for {
		if _, err := os.Stat(executable + ".ready"); err == nil {
			break
		} else if !errors.Is(err, os.ErrNotExist) {
			t.Fatal(err)
		}
		select {
		case err := <-finished:
			t.Fatalf("Grep returned before cancellation: %v", err)
		case <-lifetime.Done():
			t.Fatalf("waiting for partial grep event: %v", lifetime.Err())
		case <-ticker.C:
		}
	}
	cancel(cause)
	select {
	case err := <-finished:
		if !errors.Is(err, context.Canceled) || !errors.Is(err, cause) {
			t.Fatalf("Grep lost cancellation while decoding an interrupted event: %v", err)
		}
	case <-lifetime.Done():
		t.Fatal("canceled grep did not finish")
	}
}

func TestRunRipgrepPreservesCancellationAtOutputBudget(t *testing.T) {
	executable := blockingRipgrep(t, `printf '%s' '{"type":"summary"}'`)
	lifetime, stop := context.WithTimeout(t.Context(), 5*time.Second)
	defer stop()
	ctx, cancel := context.WithCancelCause(lifetime)
	defer cancel(nil)
	cause := errors.New("host stopped truncated content search")
	input := &cancelOnClosedGrepInput{cancel: cancel, cause: cause}
	decoder := newRipgrepDecoder(GrepOutputContent, 1, 1)
	err := runRipgrep(ctx, executable, nil, input, decoder)
	if !decoder.response.Truncated {
		t.Fatal("ripgrep did not reach the output budget")
	}
	if !errors.Is(err, context.Canceled) || !errors.Is(err, cause) {
		t.Fatalf("output budget swallowed concurrent cancellation: %v", err)
	}
}

// Wait must finish copying stdin after budget cleanup kills the child. That
// pipe closure places cancellation before the budget branch returns.
type cancelOnClosedGrepInput struct {
	cancel context.CancelCauseFunc
	cause  error
}

func (c *cancelOnClosedGrepInput) Read(data []byte) (int, error) {
	clear(data)
	return len(data), nil
}

func (c *cancelOnClosedGrepInput) WriteTo(writer io.Writer) (int64, error) {
	var written int64
	var buffer [4096]byte
	for {
		n, err := writer.Write(buffer[:])
		written += int64(n)
		if err != nil {
			c.cancel(c.cause)
			return written, err
		}
	}
}

// The script itself announces output. Exec keeps the writer open in the same
// process until cancellation or budget cleanup kills it.
func blockingRipgrep(t *testing.T, body string) string {
	t.Helper()
	executable := filepath.Join(t.TempDir(), "rg")
	script := "#!/bin/sh\nset -e\n" + body + "\nexec sleep 60\n"
	if err := os.WriteFile(executable, []byte(script), 0o700); err != nil {
		t.Fatal(err)
	}
	return executable
}
