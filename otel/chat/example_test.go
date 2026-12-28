package chat_test

import (
	"context"
	"fmt"

	"github.com/Tangerg/scope/core/chat"
	otelchat "github.com/Tangerg/scope/otel/chat"
)

func ExampleMiddleware_Call() {
	middleware, err := otelchat.NewMiddleware(otelchat.MiddlewareConfig{Provider: "example"})
	if err != nil {
		panic(err)
	}
	model := middleware.Call(chat.ModelFunc(func(context.Context, *chat.Request) (*chat.Response, error) {
		message := chat.NewAssistantMessage(chat.NewTextPart("instrumented"))
		return chat.NewResponse(&message, chat.FinishReasonStop, nil)
	}))
	request, err := chat.NewRequest(chat.NewUserMessage(chat.NewTextPart("hello")))
	if err != nil {
		panic(err)
	}
	response, err := model.Call(context.Background(), request)
	if err != nil {
		panic(err)
	}

	fmt.Println(response.Text())
	// Output:
	// instrumented
}
