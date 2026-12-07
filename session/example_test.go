package session_test

import (
	"context"
	"fmt"
	"testing"

	"github.com/Tangerg/scope/core/chat"
	"github.com/Tangerg/scope/jsonschema"
	"github.com/Tangerg/scope/session"
	"github.com/Tangerg/scope/session/inmemory"
)

func TestBatchSchemaAcceptsCanonicalWire(t *testing.T) {
	batch, err := session.NewBatch("conversation", "append", chat.NewAssistantMessage(chat.NewTextPart("answer")))
	if err != nil {
		t.Fatal(err)
	}
	schema, err := jsonschema.For[session.Batch]()
	if err != nil {
		t.Fatal(err)
	}
	wire, err := batch.MarshalJSON()
	if err != nil {
		t.Fatal(err)
	}
	if err := schema.Validate(wire); err != nil {
		t.Fatal(err)
	}
}

func Example() {
	conversationID, err := session.NewConversationID("customer-42")
	if err != nil {
		panic(err)
	}
	fmt.Println(conversationID)
	// Output: customer-42
}

func ExampleNewMiddleware() {
	store := new(inmemory.Store)
	middleware, err := session.NewMiddleware(session.MiddlewareConfig{Reader: store, Writer: store, ConversationID: "customer-42"})
	if err != nil {
		panic(err)
	}
	model := middleware.Call(chat.ModelFunc(func(context.Context, *chat.Request) (*chat.Response, error) {
		return &chat.Response{Output: &chat.Output{Message: new(chat.NewAssistantMessage(chat.NewTextPart("Hello"))), FinishReason: chat.FinishReasonStop}}, nil
	}))
	request, err := chat.NewRequest(chat.NewUserMessage(chat.NewTextPart("Hi")))
	if err != nil {
		panic(err)
	}
	response, err := model.Call(context.Background(), request)
	if err != nil {
		panic(err)
	}
	messages, err := store.Read(context.Background(), "customer-42")
	if err != nil {
		panic(err)
	}
	fmt.Println(response.Text(), len(messages))
	// Output: Hello 2
}
