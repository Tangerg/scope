package chatclient

import (
	"context"
	"errors"
	"iter"

	"github.com/samber/lo"

	"github.com/Tangerg/scope/core/chat"
	"github.com/Tangerg/scope/core/invocation"
)

var ErrNilStreamer = errors.New("chatclient: nil streamer")

// StreamClient streams from a chat model with a validated copy of every
// request. It is as safe for concurrent use as the streamer. Compose middleware
// with [chat.WrapStream] before NewStreamClient.
type StreamClient struct {
	streamer chat.Streamer
}

func NewStreamClient(streamer chat.Streamer) (StreamClient, error) {
	if lo.IsNil(streamer) {
		return StreamClient{}, ErrNilStreamer
	}
	return StreamClient{streamer: streamer}, nil
}

// Stream copies request when it is called, not when the sequence is iterated.
func (s StreamClient) Stream(ctx context.Context, request *chat.Request) iter.Seq2[*chat.ResponseDelta, error] {
	if lo.IsNil(s.streamer) {
		return errorSequence(&invocation.Failure{Kind: invocation.FailureNotExecuted, Cause: ErrInvalidClient})
	}
	prepared, err := prepareRequest(request, nil)
	if err != nil {
		return errorSequence(&invocation.Failure{Kind: invocation.FailureNotExecuted, Cause: err})
	}
	return func(yield func(*chat.ResponseDelta, error) bool) {
		sequence := s.streamer.Stream(ctx, prepared)
		if sequence == nil {
			yield(nil, chat.ErrNilStream)
			return
		}
		work := invocation.NoEvidence
		sequence(func(delta *chat.ResponseDelta, err error) bool {
			if err != nil {
				yield(nil, work.Reconcile(err))
				return false
			}
			if delta != nil {
				work = invocation.OutputObserved
			}
			return yield(delta, nil)
		})
	}
}

func errorSequence(err error) iter.Seq2[*chat.ResponseDelta, error] {
	return func(yield func(*chat.ResponseDelta, error) bool) { yield(nil, err) }
}

var _ chat.Streamer = StreamClient{}
