package run_test

import (
	"context"
	"fmt"
	"strings"

	"github.com/Tangerg/scope/agent/operation"
	"github.com/Tangerg/scope/agent/run"
)

func ExampleDispatchMiddleware() {
	ctx := context.Background()
	// A Runtime-wide middleware sees every dispatcher Effect of every Program.
	logDispatch := func(next run.Dispatcher) run.Dispatcher {
		return run.DispatcherFunc(func(ctx context.Context, request run.EffectRequest, emit run.DeltaEmitter) (run.Settlement, error) {
			fmt.Println("dispatching", request.ProgramRef().Name(), "under", request.Effect().Policy().Replay)
			return next.Dispatch(ctx, request, emit)
		})
	}
	runtime := exampleValue(run.New(ctx, run.Config{
		Build: "example", Store: run.NewMemoryStore(),
		DispatchMiddlewares: []run.DispatchMiddleware{logDispatch},
	}))
	defer func() {
		if err := runtime.Close(ctx); err != nil {
			panic(err)
		}
	}()
	program := exampleValue(operation.Compile(runtime.Compiler(), operation.Config[string, string]{
		Name: "example.shout", Description: "Upper-case the input through an external call.",
		Perform: func(_ context.Context, request operation.Request[string]) (string, error) {
			return strings.ToUpper(request.Input), nil
		},
	}))
	fmt.Println(exampleValue(runtime.Run(ctx, program, "hello")))
	// Output:
	// dispatching example.shout under never
	// HELLO
}
