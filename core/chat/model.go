package chat

import (
	"context"
	"errors"
	"iter"
)

var ErrNilStream = errors.New("chat: streamer returned a nil sequence")

// Model answers a request with a complete response. Implementations keep the
// model rules of [github.com/Tangerg/scope/core].
type Model interface {
	// Call may return a response together with an error, when a step after the
	// completed generation failed. The response still holds the generation and
	// its usage.
	Call(ctx context.Context, request *Request) (*Response, error)
}

type ModelFunc func(ctx context.Context, request *Request) (*Response, error)

func (m ModelFunc) Call(ctx context.Context, request *Request) (*Response, error) {
	return m(ctx, request)
}

// Streamer answers a request with the deltas of one response, which a
// [ResponseAccumulator] assembles. Implementations keep the streaming rules of
// [github.com/Tangerg/scope/core].
type Streamer interface {
	// Stream may yield an error after a finish reason, when a step after the
	// completed generation failed.
	Stream(ctx context.Context, request *Request) iter.Seq2[*ResponseDelta, error]
}

type StreamerFunc func(ctx context.Context, request *Request) iter.Seq2[*ResponseDelta, error]

func (s StreamerFunc) Stream(ctx context.Context, request *Request) iter.Seq2[*ResponseDelta, error] {
	return s(ctx, request)
}
