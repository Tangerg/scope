package shell

import (
	jsonv2 "encoding/json/v2"
	"errors"
	"os/exec"
	"strings"
	"testing"
	"time"
)

func skipWithoutShell(t *testing.T) {
	t.Helper()
	if _, err := exec.LookPath("/bin/sh"); err != nil {
		t.Skip("no /bin/sh available")
	}
}

func TestLocalExecutorCapturesStreamsAndExitCode(t *testing.T) {
	skipWithoutShell(t)
	out, err := mustLocalExecutor(t, LocalExecutorConfig{Directory: "."}).Run(t.Context(), Input{Cmd: "echo hello; echo oops 1>&2; exit 7"})
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if string(out.Stdout) != "hello\n" || string(out.Stderr) != "oops\n" || out.ExitCode != 7 || out.CancellationObserved {
		t.Fatalf("Run = %+v", out)
	}
}

func TestLocalExecutor_Run_Timeout(t *testing.T) {
	skipWithoutShell(t)
	start := time.Now()
	out, err := mustLocalExecutor(t, LocalExecutorConfig{Directory: "."}).Run(t.Context(), Input{
		Cmd:     "sleep 5",
		Timeout: 50 * time.Millisecond,
	})
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if !out.CancellationObserved {
		t.Errorf("CancellationObserved = false, want true")
	}
	if elapsed := time.Since(start); elapsed > 2*time.Second {
		t.Errorf("elapsed %v > 2s — timeout didn't kick in", elapsed)
	}
}

func TestLocalExecutor_Run_Dir(t *testing.T) {
	skipWithoutShell(t)
	dir := t.TempDir()
	exec := mustLocalExecutor(t, LocalExecutorConfig{Directory: dir})
	out, err := exec.Run(t.Context(), Input{Cmd: "pwd"})
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	// macOS symlinks /var → /private/var, so compare resolved suffixes.
	got := strings.TrimSpace(string(out.Stdout))
	if !strings.HasSuffix(got, strings.TrimPrefix(dir, "/private")) && got != dir {
		t.Errorf("pwd = %q, want it to run in Dir %q", got, dir)
	}
}

func TestNewLocalExecutorRejectsInvalidConfig(t *testing.T) {
	for name, config := range map[string]LocalExecutorConfig{
		"empty directory":  {},
		"blank shell":      {Directory: ".", Shell: " \t"},
		"negative maximum": {Directory: ".", MaxBytesPerStream: -1},
	} {
		if _, err := NewLocalExecutor(config); !errors.Is(err, ErrInvalidConfig) {
			t.Errorf("%s error = %v, want ErrInvalidConfig", name, err)
		}
	}
}

func TestLocalExecutor_Run_EmptyCommand(t *testing.T) {
	for _, command := range []string{"", " \t\n"} {
		_, err := mustLocalExecutor(t, LocalExecutorConfig{Directory: "."}).Run(t.Context(), Input{Cmd: command})
		if !errors.Is(err, ErrEmptyCommand) {
			t.Errorf("Run with empty Cmd: err = %v, want ErrEmptyCommand", err)
		}
	}
}

func TestLocalExecutorRejectsInvalidInput(t *testing.T) {
	if _, err := mustLocalExecutor(t, LocalExecutorConfig{Directory: "."}).Run(t.Context(), Input{Cmd: "true", Timeout: -1}); !errors.Is(err, ErrInvalidInput) {
		t.Fatalf("negative timeout error = %v, want ErrInvalidInput", err)
	}
	var nilExecutor *LocalExecutor
	if _, err := nilExecutor.Run(t.Context(), Input{Cmd: "true"}); !errors.Is(err, ErrNilExecutor) {
		t.Fatalf("nil executor error = %v, want ErrNilExecutor", err)
	}
	if _, err := new(LocalExecutor).Run(t.Context(), Input{Cmd: "true"}); !errors.Is(err, ErrInvalidConfig) {
		t.Fatalf("zero executor error = %v, want ErrInvalidConfig", err)
	}
}

// A nonzero exit is the command's completed result, not a tool failure.
func TestToolReportsANonzeroExitAsACompletedResult(t *testing.T) {
	skipWithoutShell(t)
	tool := mustTool(t, mustLocalExecutor(t, LocalExecutorConfig{Directory: "."}))
	result, err := invokeTestTool(t.Context(), tool, `{"command":"echo hi; exit 7"}`)
	if err != nil {
		t.Fatalf("Call: %v", err)
	}
	var resp Response
	if err := jsonv2.Unmarshal(result.Details, &resp); err != nil {
		t.Fatalf("Unmarshal response: %v\nbody=%s", err, result.Details)
	}
	if string(resp.Stdout.Bytes()) != "hi\n" || resp.ExitCode != 7 {
		t.Fatalf("Response = %+v", resp)
	}
}

func TestTool_Call_EnforcesPreciseInputContract(t *testing.T) {
	tool := mustTool(t, mustLocalExecutor(t, LocalExecutorConfig{Directory: "."}))
	for _, arguments := range []string{
		`{"command":"true","timeout":10}`,
		`{"command":"true","timeout_ms":600001}`,
		`{"command":"true","unknown":true}`,
		`{"command":"true"} {}`,
		`{}`,
		`{bad json}`,
	} {
		if _, err := invokeTestTool(t.Context(), tool, arguments); err == nil {
			t.Fatalf("shell accepted arguments outside its contract: %s", arguments)
		}
	}
}

func TestToolRejectsNilExecutor(t *testing.T) {
	for _, executor := range []Executor{nil, (*LocalExecutor)(nil)} {
		if _, err := NewTool(Config{Executor: executor}); !errors.Is(err, ErrNilExecutor) {
			t.Fatalf("NewTool(%#v) error = %v, want ErrNilExecutor", executor, err)
		}
	}
}

func TestBoundedBufferPreservesPrefixAcrossWrites(t *testing.T) {
	for _, tc := range []struct {
		name    string
		chunks  []string
		want    string
		dropped uint64
	}{
		{"below limit", []string{"", "abc"}, "abc", 0},
		{"exact fit", []string{"0123", "456789"}, "0123456789", 0},
		{"one oversized write", []string{"0123456789abc"}, "0123456789", 3},
		{"cross limit within a write", []string{"01234567", "89ab", "c"}, "0123456789", 3},
		{"writes after exact fill", []string{"012", "3456789", "", "a", "bc"}, "0123456789", 3},
	} {
		t.Run(tc.name, func(t *testing.T) {
			b := boundedBuffer{limit: 10}
			for _, chunk := range tc.chunks {
				if n, err := b.Write([]byte(chunk)); n != len(chunk) || err != nil {
					t.Fatalf("Write(%q) = %d, %v; want %d, nil", chunk, n, err, len(chunk))
				}
			}
			if string(b.data) != tc.want || b.dropped != tc.dropped {
				t.Fatalf("captured %q, dropped %d bytes; want %q, %d", b.data, b.dropped, tc.want, tc.dropped)
			}
		})
	}
}
