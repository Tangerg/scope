package shell

import (
	"cmp"
	"context"
	"fmt"
	"path/filepath"
	"strings"
	"time"

	"github.com/Tangerg/scope/tools/process"
)

const (
	defaultShell             = "/bin/sh"
	shellCommandFlag         = "-c"
	defaultMaxBytesPerStream = 30 * 1024
)

// LocalExecutorConfig configures a [LocalExecutor]. Directory is required and
// made absolute; it resolves relative paths but does not confine a command. An
// empty Shell selects a default.
type LocalExecutorConfig struct {
	Directory string
	Shell     string
	// MaxBytesPerStream limits stdout and stderr separately. Zero selects a
	// default.
	MaxBytesPerStream int
}

// LocalExecutor runs each command on the host in a shell, as a
// [process.Process], so background children end with the command. It is not a
// sandbox.
type LocalExecutor struct {
	directory         string
	shell             string
	maxBytesPerStream int
}

func NewLocalExecutor(config LocalExecutorConfig) (*LocalExecutor, error) {
	if config.Directory == "" {
		return nil, fmt.Errorf("%w: directory must not be empty", ErrInvalidConfig)
	}
	if strings.TrimSpace(config.Shell) == "" && config.Shell != "" {
		return nil, fmt.Errorf("%w: shell must not be blank", ErrInvalidConfig)
	}
	if config.MaxBytesPerStream < 0 {
		return nil, fmt.Errorf("%w: maximum output bytes must not be negative", ErrInvalidConfig)
	}
	directory, err := filepath.Abs(config.Directory)
	if err != nil {
		return nil, fmt.Errorf("shell.NewLocalExecutor: resolve directory %q: %w", config.Directory, err)
	}
	return &LocalExecutor{
		directory:         directory,
		shell:             cmp.Or(config.Shell, defaultShell),
		maxBytesPerStream: cmp.Or(config.MaxBytesPerStream, defaultMaxBytesPerStream),
	}, nil
}

func (l *LocalExecutor) Run(ctx context.Context, in Input) (Output, error) {
	if l == nil {
		return Output{ExitCode: -1}, ErrNilExecutor
	}
	if l.directory == "" || l.shell == "" || l.maxBytesPerStream <= 0 {
		return Output{ExitCode: -1}, ErrInvalidConfig
	}
	if err := in.Validate(); err != nil {
		return Output{ExitCode: -1}, err
	}

	runCtx := ctx
	var cancel context.CancelFunc
	if in.Timeout > 0 {
		runCtx, cancel = context.WithTimeout(ctx, in.Timeout)
		defer cancel()
	}

	stdout := &boundedBuffer{limit: l.maxBytesPerStream}
	stderr := &boundedBuffer{limit: l.maxBytesPerStream}
	command, err := process.New(runCtx, process.Config{
		Argv:      []string{l.shell, shellCommandFlag, in.Cmd},
		Directory: l.directory,
		Stdout:    stdout,
		Stderr:    stderr,
	})
	if err != nil {
		return Output{ExitCode: -1}, err
	}

	start := time.Now()
	if startErr := command.Start(); startErr != nil {
		return Output{ExitCode: -1, Duration: time.Since(start), CancellationObserved: runCtx.Err() != nil}, startErr
	}
	result, err := command.Wait()
	duration := time.Since(start)

	out := Output{
		Stdout:               stdout.data,
		Stderr:               stderr.data,
		StdoutDroppedBytes:   stdout.dropped,
		StderrDroppedBytes:   stderr.dropped,
		ExitCode:             result.ExitCode,
		Duration:             duration,
		CancellationObserved: result.CancellationObserved,
	}
	return out, err
}

type boundedBuffer struct {
	data    []byte
	limit   int
	dropped uint64
}

func (b *boundedBuffer) Write(p []byte) (int, error) {
	keep := min(len(p), b.limit-len(b.data))
	b.data = append(b.data, p[:keep]...)
	b.dropped += uint64(len(p) - keep)
	return len(p), nil
}
