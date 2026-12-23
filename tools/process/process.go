// Package process runs a local command on Unix in its own process group and
// kills the group in the end. It is not a sandbox: a descendant that starts
// another session leaves the group.
package process

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"sync"
	"time"
)

const defaultWaitDelay = time.Second

var (
	ErrInvalidConfig       = errors.New("process: invalid configuration")
	ErrNotStarted          = errors.New("process: not started")
	ErrStarted             = errors.New("process: already started")
	ErrClosed              = errors.New("process: closed")
	ErrUnsupportedPlatform = errors.New("process: process-group cleanup requires Unix")
)

// Config describes a command. Argv starts with the executable. Directory is
// required; it resolves relative paths but does not confine the command. A nil
// Env selects the environment of the host, and an empty one no variables.
//
// The caller owns Stdin, Stdout, and Stderr. As with [exec.Cmd], goroutines
// copy between the command and any of them that is not a file, and
// [Process.Close] waits until their Read or Write returns.
type Config struct {
	Argv      []string
	Directory string
	Env       []string
	Stdin     io.Reader
	Stdout    io.Writer
	Stderr    io.Writer
	// WaitDelay limits how long the pipes stay open after the command has
	// exited or was canceled, as in [exec.Cmd]. Zero selects a default.
	WaitDelay time.Duration
}

// Result is how a command ended. A non-zero ExitCode is not an error, but hides
// an error in copying the streams, as in [exec.Cmd]. An ExitCode of -1 means
// that none is known. CancellationObserved reports that the context was done by
// then, which need not be why the command ended.
type Result struct {
	ExitCode             int
	CancellationObserved bool
}

type state uint8

const (
	ready state = iota
	running
	finished
	closed
)

// Process is one run of a command, created by [New]. Its methods may be called
// concurrently.
type Process struct {
	mu       sync.Mutex
	command  *exec.Cmd
	lifetime context.Context
	cancel   context.CancelFunc
	state    state
	done     chan struct{}
	result   Result
	err      error
}

func New(ctx context.Context, config Config) (*Process, error) {
	if len(config.Argv) == 0 || config.Argv[0] == "" {
		return nil, fmt.Errorf("%w: executable must not be empty", ErrInvalidConfig)
	}
	if config.Directory == "" {
		return nil, fmt.Errorf("%w: directory must not be empty", ErrInvalidConfig)
	}
	if config.WaitDelay < 0 {
		return nil, fmt.Errorf("%w: wait delay must not be negative", ErrInvalidConfig)
	}
	directory, err := filepath.Abs(config.Directory)
	if err != nil {
		return nil, fmt.Errorf("process.New: resolve directory %q: %w", config.Directory, err)
	}
	argv := slices.Clone(config.Argv)
	lifetime, cancel := context.WithCancel(ctx)
	command := exec.CommandContext(lifetime, argv[0], argv[1:]...)
	command.Dir = directory
	command.Env = slices.Clone(config.Env)
	if config.Env == nil {
		command.Env = os.Environ()
	}
	command.Stdin = config.Stdin
	command.Stdout = config.Stdout
	command.Stderr = config.Stderr
	command.WaitDelay = cmp.Or(config.WaitDelay, defaultWaitDelay)
	if err := configureGroup(command); err != nil {
		cancel()
		return nil, err
	}
	return &Process{
		command:  command,
		lifetime: ctx,
		cancel:   cancel,
		done:     make(chan struct{}),
		result:   Result{ExitCode: -1},
	}, nil
}

// Start starts the command once. If that fails, the Process has ended, and Wait
// and Close return the same error.
func (p *Process) Start() error {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.state == finished || p.state == closed {
		return ErrClosed
	}
	if p.state == running {
		return ErrStarted
	}
	if err := p.command.Start(); err != nil {
		p.completeLocked(finished, err)
		return err
	}
	p.state = running
	go p.reap()
	return nil
}

// Wait waits until the command has ended and its process group has been killed.
// Before Start it returns [ErrNotStarted].
func (p *Process) Wait() (Result, error) {
	p.mu.Lock()
	if p.state == ready {
		p.mu.Unlock()
		return Result{ExitCode: -1}, ErrNotStarted
	}
	p.mu.Unlock()
	<-p.done
	return p.result, p.err
}

// Close kills the process group and returns the error of Wait. Before Start it
// returns nil, and Start and Wait then return [ErrClosed].
func (p *Process) Close() error {
	p.mu.Lock()
	if p.state == ready {
		p.completeLocked(closed, ErrClosed)
		p.mu.Unlock()
		return nil
	}
	if p.state == running {
		p.cancel()
	}
	p.mu.Unlock()
	<-p.done
	if p.state == closed {
		return nil
	}
	return p.err
}

func (p *Process) reap() {
	err := p.command.Wait()
	cleanupErr := p.command.Cancel()
	if _, exited := errors.AsType[*exec.ExitError](err); exited {
		err = nil
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.command.ProcessState != nil {
		p.result.ExitCode = p.command.ProcessState.ExitCode()
	}
	p.completeLocked(finished, errors.Join(err, cleanupErr))
}

func (p *Process) completeLocked(terminal state, err error) {
	p.cancel()
	p.state = terminal
	p.result.CancellationObserved = p.lifetime.Err() != nil
	p.err = err
	close(p.done)
}
