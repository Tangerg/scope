package run_test

import (
	"context"
	"errors"
	"fmt"

	"github.com/Tangerg/scope/agent/run"
	"github.com/Tangerg/scope/jsonschema"
)

func ExampleBind() {
	ctx := context.Background()
	runtime := exampleValue(run.New(ctx, run.Config{Build: "example", Store: run.NewMemoryStore()}))
	defer func() {
		if err := runtime.Close(ctx); err != nil {
			panic(err)
		}
	}()
	schema := exampleValue(jsonschema.For[string]())
	descriptor := exampleValue(run.NewDescriptor(run.DescriptorConfig{
		Name: "example.echo", Description: "Return the admitted input.", InputSchema: schema, OutputSchema: schema,
	}))
	program := exampleValue(run.Bind[string, string](runtime.Compiler(), run.BindingConfig{
		Definition: echoDefinition{descriptor: descriptor},
	}))
	output := exampleValue(runtime.Run(ctx, program, "hello"))
	fmt.Println(output)
	// Output: hello
}

func exampleValue[T any](value T, err error) T {
	if err != nil {
		panic(err)
	}
	return value
}

// A process that ends in its first Step is never captured, so it has no state.
var errEchoHasNoState = errors.New("example: echo ends in its first Step")

type echoDefinition struct{ descriptor run.Descriptor }

func (e echoDefinition) Descriptor() run.Descriptor { return e.descriptor }

func (echoDefinition) Start(input run.Payload) (run.Execution, error) {
	return echoExecution{input: input}, nil
}

func (echoDefinition) Restore(context.Context, run.RestorePoint) (run.Execution, error) {
	return nil, errEchoHasNoState
}

type echoExecution struct{ input run.Payload }

func (e echoExecution) Snapshot() (run.ExecutionState, error) {
	return run.ExecutionState{}, errEchoHasNoState
}

func (e echoExecution) Step(_ context.Context, turn run.Turn) (run.Transition, error) {
	return run.Complete(uint32(turn.Messages.Len()), e.input)
}
