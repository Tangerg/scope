package session_test

import (
	"context"
	"fmt"

	"go.opentelemetry.io/otel/metric/noop"
	tracenoop "go.opentelemetry.io/otel/trace/noop"

	"github.com/Tangerg/scope/core/chat"
	otelsession "github.com/Tangerg/scope/otel/session"
	"github.com/Tangerg/scope/session"
	"github.com/Tangerg/scope/session/inmemory"
)

func Example() {
	ctx := context.Background()
	middleware, err := otelsession.NewMiddleware(otelsession.MiddlewareConfig{System: "inmemory", MeterProvider: noop.NewMeterProvider(), TracerProvider: tracenoop.NewTracerProvider()})
	if err != nil {
		panic(err)
	}
	store := middleware.Store(new(inmemory.Store))
	batch, err := session.NewBatch("conversation", "first", chat.NewUserMessage(chat.NewTextPart("Hello")))
	if err != nil {
		panic(err)
	}
	receipt, err := store.Append(ctx, batch)
	if err != nil {
		panic(err)
	}
	fmt.Println(receipt.ID)
	// Output: first
}
