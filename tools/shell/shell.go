package shell

import (
	"context"
	"fmt"
	"strings"
	"time"
)

// Executor runs shell commands. It decides on the directory, the environment,
// and the limits.
type Executor interface {
	// Run executes a command until it ends, ctx is done, or in.Timeout has
	// passed. A non-zero exit code is not an error. After an error the command
	// may have had effects, and Output holds what was observed.
	Run(ctx context.Context, in Input) (Output, error)
}

type Input struct {
	Cmd string

	// Timeout applies in addition to ctx. Zero sets none.
	Timeout time.Duration
}

func (i Input) Validate() error {
	if strings.TrimSpace(i.Cmd) == "" {
		return ErrEmptyCommand
	}
	if i.Timeout < 0 {
		return fmt.Errorf("%w: timeout must not be negative", ErrInvalidInput)
	}
	return nil
}

// Output is what was observed of a command. An ExitCode of -1 means that none
// is known.
type Output struct {
	Stdout   []byte
	Stderr   []byte
	ExitCode int
	Duration time.Duration
	// StdoutDroppedBytes and StderrDroppedBytes count the bytes that were
	// received but not kept.
	StdoutDroppedBytes uint64
	StderrDroppedBytes uint64

	// CancellationObserved reports that the command was canceled or timed out
	// before it ended, which need not be why it ended.
	CancellationObserved bool
}
