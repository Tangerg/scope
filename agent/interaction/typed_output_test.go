package interaction_test

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/Tangerg/scope/agent/interaction"
	"github.com/Tangerg/scope/agent/run"
	"github.com/Tangerg/scope/core/chat"
	"github.com/Tangerg/scope/core/chatclient"
)

func ExamplePrepareTypedOutput() {
	ctx := context.Background()
	type value struct {
		Answer int `json:"answer"`
	}
	format := exampleValue(chatclient.JSONSchema[value](chatclient.JSONSchemaConfig{Name: "number"}))
	var calls int
	model := chat.ModelFunc(func(_ context.Context, request *chat.Request) (*chat.Response, error) {
		calls++
		if request.Options.OutputFormat == nil || request.Options.OutputFormat.Name != "number" {
			return nil, errors.New("outgoing request lost the typed output format")
		}
		text := `{"answer":"wrong type"}`
		if calls == 2 {
			if !strings.Contains(request.Messages[len(request.Messages)-1].Text(), "output format") {
				return nil, errors.New("correction request lost its feedback")
			}
			text = `{"answer":42}`
		}
		message := chat.NewAssistantMessage(chat.NewTextPart(text))
		return chat.NewResponse(&chat.Output{Message: &message, FinishReason: chat.FinishReasonStop}, nil)
	})
	config, input, err := interaction.PrepareTypedOutput(interaction.Config{
		Name: "typed.example", Description: "Return a typed value.", Revision: "typed-v1", Model: interaction.CallModel(model), MaxModelCalls: run.NewQuota(2),
	}, interaction.Input{Messages: []chat.Message{chat.NewUserMessage(chat.NewTextPart("Return the answer."))}}, format)
	if err != nil {
		panic(err)
	}
	runtime := exampleValue(run.New(ctx, run.Config{Build: "typed-example", Store: run.NewMemoryStore()}))
	defer runtime.Close(ctx)
	program := exampleValue(interaction.Compile(runtime.Compiler(), config))
	output := exampleValue(runtime.Run(ctx, program, input))
	answer := exampleValue(format.Decode(output.ModelResponse))
	fmt.Println(answer.Answer, calls)
	// Output: 42 2
}
