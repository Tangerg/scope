package moderation

import "context"

// Model classifies texts. Implementations keep the model rules of
// [github.com/Tangerg/scope/core].
type Model interface {
	Call(ctx context.Context, request *Request) (*Response, error)
}

type ModelFunc func(context.Context, *Request) (*Response, error)

func (m ModelFunc) Call(ctx context.Context, request *Request) (*Response, error) {
	return m(ctx, request)
}
