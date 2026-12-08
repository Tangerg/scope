package decision

import (
	"context"
	"errors"
)

var (
	ErrInvalidOptions  = errors.New("decision: invalid options")
	ErrInvalidRequest  = errors.New("decision: invalid request")
	ErrInvalidResponse = errors.New("decision: invalid response")
)

// Model is the provider-neutral decision SPI. Implementations validate requests
// before I/O, preserve context error identity, and return responses that pass
// [Response.ValidateFor]. Invocation errors describe evidence for the whole call.
type Model interface {
	// Call borrows request for the duration of the call without mutating it.
	// The returned response belongs to the caller. A valid judgment may
	// accompany a postprocessing error and retains its reported usage.
	Call(ctx context.Context, request *Request) (*Response, error)
}

type ModelFunc func(context.Context, *Request) (*Response, error)

func (m ModelFunc) Call(ctx context.Context, request *Request) (*Response, error) {
	return m(ctx, request)
}
