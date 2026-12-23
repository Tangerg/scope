package coordination_test

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/Tangerg/scope/agent/coordination"
	"github.com/Tangerg/scope/agent/operation"
	"github.com/Tangerg/scope/agent/run"
)

func must[T any](value T, err error) T {
	if err != nil {
		panic(err)
	}
	return value
}

func ExampleCompileCleanup() {
	ctx, stop := context.WithCancel(context.Background())
	runtime := must(run.New(ctx, run.Config{Build: "example", Store: run.NewMemoryStore()}))
	build := must(operation.Compile(runtime.Build(), operation.Config[string, string]{
		Name: "example.build", Description: "Build in a workspace until it is stopped.",
		Perform: func(ctx context.Context, request operation.Request[string]) (string, error) {
			fmt.Println("building in", request.Input)
			stop()
			<-ctx.Done()
			return "", ctx.Err()
		},
	}))
	release := must(operation.Compile(runtime.Build(), operation.Config[coordination.CleanupInput[string], struct{}]{
		Name: "example.release", Description: "Release a workspace.", Safety: operation.Idempotent,
		Perform: func(_ context.Context, request operation.Request[coordination.CleanupInput[string]]) (struct{}, error) {
			fmt.Println("released", request.Input.Input, "after the build was", request.Input.Termination.Status())
			return struct{}{}, nil
		},
	}))
	program := must(coordination.CompileCleanup[string, string](runtime.Build(), coordination.CleanupConfig{
		Name: "example.workspace", Description: "Build in a workspace and always release it.",
		Body: run.ChildBinding{Program: build.Erase()}, Cleanup: run.ChildBinding{Program: release.Erase()},
		Grace: 30 * time.Second,
	}))
	_, err := runtime.Run(ctx, program, "workspace-1")
	fmt.Println("canceled:", errors.Is(err, context.Canceled))
	// Output:
	// building in workspace-1
	// released workspace-1 after the build was canceled
	// canceled: true
}
