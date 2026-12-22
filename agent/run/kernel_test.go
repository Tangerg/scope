package run

import (
	"context"
)

func controlValue[T any](value T, err error) T {
	if err != nil {
		panic(err)
	}
	return value
}

func observeOutcome(ctx context.Context, runtime *Runtime, program Program[Payload, Payload], input Payload) (Result[Payload], error) {
	handle, err := runtime.Start(ctx, program, StartRequest[Payload]{ID: hostStartID(), Input: input})
	if err != nil {
		return Result[Payload]{}, err
	}
	return handle.Await(ctx)
}
