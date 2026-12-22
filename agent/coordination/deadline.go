package coordination

import (
	"context"
	"errors"
	"time"

	"github.com/Tangerg/scope/agent/operation"
	"github.com/Tangerg/scope/agent/run"
)

type DeadlineConfig struct {
	Name        string
	Description string
}

// CompileDeadline returns the Program that completes with its input once that
// absolute instant is reached. Waiting leaves nothing behind, so it is a
// read-only operation: canceling it ends the wait, and recovery waits again.
func CompileDeadline(compiler *run.Compiler, config DeadlineConfig) (run.Program[time.Time, time.Time], error) {
	return operation.Compile(compiler, operation.Config[time.Time, time.Time]{
		Name: config.Name, Description: config.Description, Perform: waitUntil, Safety: operation.ReadOnly,
	})
}

// errZeroDeadline separates a missing deadline from one that has passed.
var errZeroDeadline = errors.New("coordination: an absolute deadline is required")

func waitUntil(ctx context.Context, request operation.Request[time.Time]) (time.Time, error) {
	deadline := request.Input
	if deadline.IsZero() {
		return time.Time{}, errZeroDeadline
	}
	timer := time.NewTimer(time.Until(deadline))
	defer timer.Stop()
	for {
		select {
		case <-ctx.Done():
			if time.Now().Before(deadline) {
				return time.Time{}, ctx.Err()
			}
			return deadline, nil
		case <-timer.C:
			// A duration limit or wall-clock adjustment can leave the absolute deadline ahead.
			remaining := time.Until(deadline)
			if remaining <= 0 {
				return deadline, nil
			}
			timer.Reset(remaining)
		}
	}
}
