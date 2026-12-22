package runtest

import (
	"context"
	"crypto/rand"
	"errors"

	"github.com/Tangerg/scope/agent/run"
)

// RunToExit starts program and awaits its Result, including one that ends in
// failure. When ctx is canceled it cancels the process and allows it a bounded
// interval to drain; an Unknown external outcome stays in the log without
// delaying the canceled Result.
func RunToExit(ctx context.Context, runtime *run.Runtime, program run.Program[run.Payload, run.Payload], input run.Payload) (run.Result[run.Payload], error) {
	handle, err := runtime.Start(ctx, program, run.StartRequest[run.Payload]{ID: run.StartID{Scope: "conformance", Key: rand.Text()}, Input: input})
	if err != nil {
		return run.Result[run.Payload]{}, err
	}
	result, awaitErr := handle.Await(ctx)
	if awaitErr == nil || ctx.Err() == nil {
		return result, awaitErr
	}
	cleanup, cancel := context.WithTimeout(context.WithoutCancel(ctx), conformanceTimeout)
	defer cancel()
	cancelErr := handle.Cancel(cleanup, run.Cancellation{Target: handle.ID(), Reason: "conformance caller canceled"})
	result, cleanupErr := handle.Await(cleanup)
	if cleanupErr != nil {
		return run.Result[run.Payload]{}, errors.Join(awaitErr, cancelErr, cleanupErr)
	}
	if cancelErr != nil && !errors.Is(cancelErr, run.ErrClosed) && !errors.Is(cancelErr, run.ErrProcessFinished) {
		return result, errors.Join(awaitErr, cancelErr)
	}
	return result, nil
}
