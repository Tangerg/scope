package operation_test

import (
	"context"
	"fmt"

	"github.com/Tangerg/scope/agent/operation"
	"github.com/Tangerg/scope/agent/run"
	"github.com/Tangerg/scope/agent/workflow"
)

// A workflow computes in Transforms and leaves the external read to an
// operation it calls.
func ExampleCompile() {
	ctx := context.Background()
	runtime := must(run.New(ctx, run.Config{Build: "example", Store: run.NewMemoryStore()}))
	defer func() {
		if err := runtime.Close(ctx); err != nil {
			panic(err)
		}
	}()
	inventory := map[string]int{"keyboard": 3}
	stock := must(operation.Compile(runtime.Build(), operation.Config[string, int]{
		Name: "example.stock", Description: "Read the stock of one item.", Safety: operation.ReadOnly,
		Perform: func(_ context.Context, request operation.Request[string]) (int, error) {
			count, found := inventory[request.Input]
			if !found {
				return 0, fmt.Errorf("unknown item %q", request.Input)
			}
			return count, nil
		},
	}))
	read := must(workflow.Call("read", run.ChildBinding{Program: stock.Erase()}))
	report := must(workflow.Transform("report", func(count int) (string, error) {
		return fmt.Sprintf("%d in stock", count), nil
	}))
	program := must(workflow.Compile[string, string](runtime.Build(), workflow.Config{
		Name: "example.report", Description: "Report the stock of one item.",
		Stages: []workflow.Stage{read, report}, Revision: "report-1",
	}))
	fmt.Println(must(runtime.Run(ctx, program, "keyboard")))
	// Output: 3 in stock
}
