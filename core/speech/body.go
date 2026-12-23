package speech

import (
	"context"
	"errors"
	"fmt"
	"io"
	"iter"
	"sync"

	"github.com/samber/lo"

	"github.com/Tangerg/scope/core/invocation"
	"github.com/Tangerg/scope/core/metadata"
)

const bodyChunkSize = 16 * 1024

// StreamBody streams an audio body that a provider has started to send. Every
// response carries its own copy of responseMetadata. The sequence closes body
// when iteration ends.
//
// A failed read, close, or context is a failure of unknown outcome, because the
// provider had already accepted the call. A body without audio is
// [ErrInvalidResponse].
func StreamBody(ctx context.Context, body io.ReadCloser, mimeType string, responseMetadata ResponseMetadata) iter.Seq2[*Response, error] {
	return func(yield func(*Response, error) bool) {
		if lo.IsNil(body) {
			yield(nil, fmt.Errorf("%w: nil audio body", ErrInvalidResponse))
			return
		}
		closeBody := sync.OnceValue(body.Close)
		defer func() { _ = closeBody() }()

		buffer := make([]byte, bodyChunkSize)
		received := false
		for {
			read, readErr := body.Read(buffer)
			if read > 0 {
				response, err := newBodyResponse(mimeType, buffer[:read], responseMetadata)
				if err != nil {
					yield(nil, err)
					return
				}
				received = true
				if !yield(response, nil) {
					return
				}
			}
			if readErr == nil {
				continue
			}
			cause := readErr
			if readErr == io.EOF {
				cause = ctx.Err()
			}
			if err := errors.Join(cause, closeBody()); err != nil {
				yield(nil, &invocation.Failure{Kind: invocation.FailureUnknown, Cause: err})
			} else if !received {
				yield(nil, fmt.Errorf("%w: stream returned no audio", ErrInvalidResponse))
			}
			return
		}
	}
}

func newBodyResponse(mimeType string, audio []byte, responseMetadata ResponseMetadata) (*Response, error) {
	output, err := NewOutput(mimeType, audio, metadata.Map{})
	if err != nil {
		return nil, err
	}
	responseMetadata.Extra = responseMetadata.Extra.Clone()
	return NewResponse(output, &responseMetadata)
}
