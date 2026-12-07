// Package exampletest checks runtime behavior shared by the agent examples.
package exampletest

import (
	"context"
	"sync/atomic"
	"testing"

	"github.com/Tangerg/scope/agent/run"
	"github.com/Tangerg/scope/agent/run/runtest"
)

func CheckChildCancellation[I, O any](t *testing.T, build func(*run.Compiler) (run.Program[I, O], error), input any) {
	t.Helper()
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	var entered, joined atomic.Int32
	runtime, err := run.New(t.Context(), run.Config{
		Build: "example-cancellation",
		Store: run.NewMemoryStore(),
		ProcessAdmitter: run.ProcessAdmitterFunc(func(admissionContext context.Context, admission run.ProcessAdmission) error {
			if _, child := admission.ProcessID().Parent(); !child {
				return nil
			}
			entered.Add(1)
			defer joined.Add(1)
			cancel()
			// Keep admission pending until the runtime delivers the caller's cancellation.
			<-admissionContext.Done()
			return admissionContext.Err()
		}),
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if closeErr := runtime.Close(context.WithoutCancel(ctx)); closeErr != nil {
			t.Error(closeErr)
		}
	})
	root, err := build(runtime.Compiler())
	if err != nil {
		t.Fatal(err)
	}
	payload, err := root.Descriptor().EncodeInput(input)
	if err != nil {
		t.Fatal(err)
	}
	result, err := runtest.Observe(ctx, runtime, root.Erase(), payload)
	if err != nil {
		t.Fatal(err)
	}
	if status := result.Termination().Status(); status != run.StatusCanceled {
		t.Fatalf("status = %s, want %s", status, run.StatusCanceled)
	}
	if started, finished := entered.Load(), joined.Load(); started == 0 || finished != started {
		t.Fatalf("child admissions entered = %d, joined = %d", started, finished)
	}
}
