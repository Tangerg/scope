package examples_test

import (
	"context"
	"errors"
	"fmt"
	"sync/atomic"
	"time"

	"github.com/Tangerg/scope/agent/interaction"
	"github.com/Tangerg/scope/agent/run"
	"github.com/Tangerg/scope/core/chat"
	"github.com/Tangerg/scope/core/tool"
	"github.com/Tangerg/scope/tools/approval"
)

func Example_approval() {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	store := run.NewMemoryStore()
	config := run.Config{Build: "example.approval", Store: store}
	runtime := contractValue(run.New(ctx, config))
	defer runtime.Close(ctx)
	var calls atomic.Int32
	executable := contractValue(tool.NewFunc(tool.FuncConfig{Name: "quote", Effect: tool.EffectUnsafe}, func(_ context.Context, request struct {
		Order string `json:"order"`
	}) (string, error) {
		calls.Add(1)
		return request.Order + " confirmed", nil
	}))
	approved := contractValue(approval.New(approval.Config{Tool: executable, Prompt: "Confirm this order quote."}))
	tools := contractValue(interaction.NewToolSet(interaction.ToolSetConfig{Entries: []interaction.ToolEntry{{Tool: approved}}}))
	program := contractInteraction(runtime.Compiler(), interaction.Config{Name: "example.approval", Description: "Request approval before processing the order.", Tools: tools},
		chat.ModelFunc(func(_ context.Context, request *chat.Request) (*chat.Response, error) {
			if len(request.Messages) == 1 {
				return contractToolCall("quote", `{"order":"A-24"}`), nil
			}
			text, _ := request.Messages[len(request.Messages)-1].Parts[0].ToolResult.Output.Text()
			return contractText(text), nil
		}))
	handle := contractValue(runtime.Start(ctx, program, run.StartRequest[interaction.Input]{
		ID:    run.StartID{Scope: "example", Key: "quote"},
		Input: interaction.Input{Messages: []chat.Message{chat.NewUserMessage(chat.NewTextPart("Process the order."))}},
	}))
	var question interaction.PendingToolInput
	for view, err := range runtime.Watch(ctx, handle.ID()) {
		if err != nil {
			panic(err)
		}
		if waits := interaction.PendingToolInputs(program, view); len(waits) != 0 {
			question = waits[0]
			break
		}
	}
	if !question.Valid() {
		panic(errors.New("approval wait not recorded"))
	}
	fmt.Println("Calls before approval", calls.Load())
	if err := runtime.Close(ctx); err != nil {
		panic(err)
	}
	replacement := contractValue(run.New(ctx, config))
	defer replacement.Close(ctx)
	resumed := contractValue(replacement.Recover(ctx, program, handle.ID()))
	if err := resumed.Answer(ctx, question.WaitKey(), true); err != nil {
		panic(err)
	}
	result := contractValue(resumed.Await(ctx))
	output := contractValue(result.Output())
	fmt.Println("Same run", result.ProcessID() == handle.ID())
	fmt.Println(output.ModelResponse.Text(), calls.Load())
	// Output:
	// Calls before approval 0
	// Same run true
	// A-24 confirmed 1
}
