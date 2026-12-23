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

// Model answers every question of a request. Implementations keep the model
// rules of [github.com/Tangerg/scope/core].
type Model interface {
	// Call may return a response together with an error, when a step after the
	// completed judgment failed. The response still holds its usage.
	Call(ctx context.Context, request Request) (*Response, error)
}

type ModelFunc func(context.Context, Request) (*Response, error)

func (m ModelFunc) Call(ctx context.Context, request Request) (*Response, error) {
	return m(ctx, request)
}
