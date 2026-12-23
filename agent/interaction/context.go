package interaction

import (
	"context"
	"fmt"

	"github.com/Tangerg/scope/agent/run"
	"github.com/Tangerg/scope/core/chat"
)

// ContextPolicy returns the messages that replace the retained context before a
// model call. The request is the one that call would send, tool definitions
// included. It keeps the rules for Step callbacks of
// [github.com/Tangerg/scope/agent].
type ContextPolicy func(request *chat.Request) ([]chat.Message, error)

// ContextInvocation is one preparation of the context of a model call. Effect
// identifies the preparation.
type ContextInvocation struct {
	Effect run.EffectRequest

	offered    *modelRequest
	definition *definition
}

// Sequence is the sequence of the model call, or zero for the zero
// ContextInvocation.
func (c ContextInvocation) Sequence() uint64 {
	if c.offered == nil {
		return 0
	}
	return c.offered.sequence
}

// Request returns a copy of the request the call would send, or nil for the
// zero ContextInvocation.
func (c ContextInvocation) Request() *chat.Request {
	if c.offered == nil {
		return nil
	}
	return c.offered.offer(c.definition, nil).Clone()
}

// RequestFor returns a copy of the request the call would send with prepared,
// including the tools its messages disclose.
func (c ContextInvocation) RequestFor(prepared PreparedContext) (*chat.Request, error) {
	retained, err := c.admit(prepared)
	if err != nil {
		return nil, err
	}
	return retained.offer(c.definition, prepared.Request).Clone(), nil
}

func (c ContextInvocation) admit(prepared PreparedContext) (modelRequest, error) {
	if c.offered == nil {
		return modelRequest{}, fmt.Errorf("%w: a bound context preparation is required", ErrInvalidProtocol)
	}
	if err := prepared.validate(c.definition); err != nil {
		return modelRequest{}, err
	}
	return prepared.admit(c.definition, *c.offered)
}

// PreparedContext is the result of one preparation. The zero value changes
// nothing.
type PreparedContext struct {
	// Messages replaces the retained conversation. Nil keeps it, and an empty
	// non-nil slice is an error.
	Messages []chat.Message
	// Request replaces the messages and options of this call alone. The Program
	// still supplies the tools and a typed output format, and the messages must
	// keep the replay records of the retained context.
	Request *Input
	// Annotation is data for the Host, returned in ModelCallIntent.
	Annotation run.Payload
}

func (p PreparedContext) validate(d *definition) error {
	if p.Messages != nil {
		if err := (Input{Messages: p.Messages}).Validate(); err != nil {
			return fmt.Errorf("%w: prepared context: %w", ErrInvalidProtocol, err)
		}
	}
	if p.Request != nil {
		if err := p.Request.Validate(); err != nil {
			return fmt.Errorf("%w: prepared request: %w", ErrInvalidProtocol, err)
		}
		if err := d.output.admit(*p.Request); err != nil {
			return fmt.Errorf("%w: prepared request: %w", ErrInvalidProtocol, err)
		}
	}
	return nil
}

func (p PreparedContext) admit(d *definition, offered modelRequest) (modelRequest, error) {
	if p.Messages != nil {
		retained, err := offered.replace(d, p.Messages)
		if err != nil {
			return modelRequest{}, err
		}
		offered = retained
	}
	if p.Request != nil {
		if _, err := offered.replace(d, p.Request.Messages); err != nil {
			return modelRequest{}, err
		}
	}
	return offered, nil
}

// ContextPreparer prepares the context of a model call with external work, such
// as a summary, in an Effect of its own. Steering received meanwhile discards
// the preparation and starts another one, in another Effect, for the same model
// call.
type ContextPreparer interface {
	// PrepareContext leaves its Effect Unknown when it returns an error, unless
	// that is an invocation.Failure that establishes the outcome of all the
	// work done, including that of another preparer it called.
	PrepareContext(ctx context.Context, invocation ContextInvocation) (PreparedContext, error)
}

type ContextPreparerFunc func(ctx context.Context, invocation ContextInvocation) (PreparedContext, error)

func (c ContextPreparerFunc) PrepareContext(ctx context.Context, invocation ContextInvocation) (PreparedContext, error) {
	return c(ctx, invocation)
}

// PreparationTrigger decides whether to prepare the context of a model call,
// given the sequence of the call and the request it would send. It keeps the
// rules for Step callbacks of [github.com/Tangerg/scope/agent].
type PreparationTrigger func(sequence uint64, request *chat.Request) bool
