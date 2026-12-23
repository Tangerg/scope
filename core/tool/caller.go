package tool

import "context"

// Caller executes an admitted call. It returns a completed result even when ctx
// was canceled meanwhile.
type Caller interface {
	Call(context.Context, Invocation) (Result, error)
}

type CallerFunc func(context.Context, Invocation) (Result, error)

func (c CallerFunc) Call(ctx context.Context, invocation Invocation) (Result, error) {
	return c(ctx, invocation)
}
