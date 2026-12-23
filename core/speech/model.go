package speech

import (
	"context"
	"iter"
)

// Model speaks a text. Implementations keep the model rules of
// [github.com/Tangerg/scope/core].
type Model interface {
	Call(ctx context.Context, request *Request) (*Response, error)
}

type ModelFunc func(context.Context, *Request) (*Response, error)

func (m ModelFunc) Call(ctx context.Context, request *Request) (*Response, error) {
	return m(ctx, request)
}

// Streamer yields the speech as it is produced. Implementations keep the
// streaming rules of [github.com/Tangerg/scope/core].
type Streamer interface {
	Stream(ctx context.Context, request *Request) iter.Seq2[*Response, error]
}

type StreamerFunc func(context.Context, *Request) iter.Seq2[*Response, error]

func (s StreamerFunc) Stream(ctx context.Context, request *Request) iter.Seq2[*Response, error] {
	return s(ctx, request)
}
