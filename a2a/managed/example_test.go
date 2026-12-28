package managed_test

import (
	"context"
	"fmt"

	sdka2a "github.com/a2aproject/a2a-go/v2/a2a"

	"github.com/Tangerg/scope/a2a/managed"
	"github.com/Tangerg/scope/agent/interaction"
	"github.com/Tangerg/scope/agent/run"
	"github.com/Tangerg/scope/core/chat"
)

func ExampleNewHTTPHandler() {
	ctx := context.Background()
	model := chat.ModelFunc(func(context.Context, *chat.Request) (*chat.Response, error) {
		return &chat.Response{Message: new(chat.NewAssistantMessage(chat.NewTextPart("Hello"))), FinishReason: chat.FinishReasonStop}, nil
	})
	runtime, err := run.New(ctx, run.Config{Build: "greeter-example", Store: run.NewMemoryStore()})
	if err != nil {
		panic(err)
	}
	program, err := interaction.Compile(runtime.Build(), interaction.Config{Name: "public.greeter", Description: "Answer a greeting", Model: interaction.CallModel(model)})
	if err != nil {
		panic(err)
	}
	defer runtime.Close(ctx)
	_, err = managed.NewHTTPHandler(managed.Config{Runtime: runtime, Program: program.Erase(), Service: "greeter", Authority: func(context.Context, string) (string, error) { return "public", nil }, Card: &sdka2a.AgentCard{Name: "greeter", SupportedInterfaces: []*sdka2a.AgentInterface{sdka2a.NewAgentInterface("https://agent.example/rpc", sdka2a.TransportProtocolJSONRPC)}}})
	fmt.Println(err)
	// Output: <nil>
}
