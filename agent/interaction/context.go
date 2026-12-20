package interaction

import (
	"context"
	"fmt"

	"github.com/samber/lo"

	"github.com/Tangerg/scope/agent/run"
	"github.com/Tangerg/scope/core/chat"
)

// ContextPolicy rewrites the retained context before each model call from the
// request that call would send, Tool definitions included, and returns the
// replacement messages. It runs inside the Step and is replayed on recovery,
// so it must be deterministic and bounded, perform no I/O, and neither mutate
// nor retain request. Revision covers it. Use ContextPreparer for retrieval or
// model-based summaries.
type ContextPolicy func(request *chat.Request) ([]chat.Message, error)

// ContextInvocation binds a preparation to its original model request.
// Its Effect identifies the preparation. Its Epoch fences the external
// writes of a superseded writer.
type ContextInvocation struct {
	Effect run.EffectRequest

	preparation *modelRequest
	definition  *definition
}

// Sequence returns the prospective model-call sequence, or zero if unbound.
func (c ContextInvocation) Sequence() uint64 {
	if c.preparation == nil {
		return 0
	}
	return c.preparation.ModelCallSequence
}

// Request returns an independent copy of the original request. Inspectors
// such as token counters cannot rewrite the context a reducer receives.
func (c ContextInvocation) Request() *chat.Request {
	if c.preparation == nil {
		return nil
	}
	return c.preparation.request()
}

// RequestFor projects the independent request this preparation would send,
// including the tools disclosed by the retained messages.
func (c ContextInvocation) RequestFor(prepared PreparedContext) (*chat.Request, error) {
	if c.preparation == nil {
		return nil, fmt.Errorf("%w: a bound context preparation is required", ErrInvalidProtocol)
	}
	if err := prepared.validate(); err != nil {
		return nil, err
	}
	call, err := prepared.bind(c.definition, *c.preparation)
	if err != nil {
		return nil, err
	}
	return call.request(), nil
}

// PreparedContext describes the changes made by one preparation. The zero
// value keeps the checked request intact.
type PreparedContext struct {
	// Messages replaces the retained conversation. Nil keeps the messages
	// presented to the preparer. An explicit replacement must be nonempty.
	Messages []chat.Message `json:"messages,omitzero"`
	// Request overrides messages and options for this call alone. It inherits
	// the retained tools and must preserve the retained context's replay records.
	Request *Input `json:"request,omitzero"`
	// Annotation is opaque Host data exposed on the resulting model call intent.
	Annotation run.Payload `json:"annotation,omitzero"`
}

func (p PreparedContext) validate() error {
	if p.Messages != nil {
		if err := (Input{Messages: p.Messages}).Validate(); err != nil {
			return fmt.Errorf("%w: prepared context: %w", ErrInvalidProtocol, err)
		}
	}
	if p.Request != nil {
		if err := p.Request.Validate(); err != nil {
			return fmt.Errorf("%w: prepared request: %w", ErrInvalidProtocol, err)
		}
	}
	return nil
}

func (p PreparedContext) bind(d *definition, offer modelRequest) (modelCall, error) {
	retained, err := p.admit(d, &offer)
	if err != nil {
		return modelCall{}, err
	}
	if p.Messages != nil {
		offer = retained.offer(d, offer.ModelCallSequence, offer.AppliedSteerSignalIDs)
	}
	return modelCall{modelRequest: offer, Sent: p.Request, Annotation: p.Annotation}, nil
}

// A settlement must prove replay without rebuilding a tool catalog.
func (p PreparedContext) admit(d *definition, original *modelRequest) (workingContext, error) {
	current := original.Request
	if p.Messages != nil {
		replaced, err := current.replace(d.tools, p.Messages)
		if err != nil {
			return workingContext{}, err
		}
		current = replaced
	}
	if p.Request != nil {
		if err := chat.ValidateContextReplacement(current.Messages, p.Request.Messages, d.tools.discovery != nil); err != nil {
			return workingContext{}, err
		}
	}
	return current, nil
}

// A ContextReducer prepares a replacement for a selected model call.
type ContextReducer interface {
	// PrepareContext runs inside a recorded Effect. An error leaves the
	// Effect Unknown unless it is a ContextFailure proving a definite outcome.
	PrepareContext(ctx context.Context, invocation ContextInvocation) (PreparedContext, error)
}

// ContextPreparer rewrites the retained context through external work, such as
// a model summary, as its own recorded Effect before a model call. Steering
// received during preparation revises the input. The same model-call sequence
// can then have a new preparation Effect with a different identity.
type ContextPreparer interface {
	ContextReducer

	// PreparationTrigger returns the predicate deciding, before each model
	// call, whether PrepareContext runs. It receives the call's sequence and
	// the request the call would send. Compile reads it once; the predicate
	// then runs inside the Step and is replayed on recovery, so it must be
	// deterministic and bounded, neither mutate nor retain its arguments, and
	// capture neither the preparer nor any backend. Nil is a configuration
	// error. Revision covers it.
	PreparationTrigger() func(sequence uint64, request *chat.Request) bool
}

// freezeTrigger reads the trigger of preparer once, so the Step side
// keeps a frozen predicate and never the preparer itself.
func freezeTrigger(preparer ContextPreparer) (trigger func(uint64, *chat.Request) bool, err error) {
	if preparer == nil {
		return nil, nil
	}
	if lo.IsNil(preparer) {
		return nil, fmt.Errorf("%w: ContextPreparer is typed nil", ErrInvalidConfig)
	}
	defer func() {
		if recovered := recover(); recovered != nil {
			trigger, err = nil, fmt.Errorf("%w: %w", ErrInvalidConfig, &run.CallbackPanicError{Operation: "ContextPreparer.PreparationTrigger", Value: recovered})
		}
	}()
	if trigger = preparer.PreparationTrigger(); trigger == nil {
		return nil, fmt.Errorf("%w: ContextPreparer.PreparationTrigger returned nil", ErrInvalidConfig)
	}
	return trigger, nil
}

// ContextFailure reports a definite rejection by a context preparer; an
// ordinary transport error cannot establish this guarantee.
type ContextFailure struct{ Cause error }

func (c *ContextFailure) Error() string {
	return fmt.Sprintf("interaction: context preparation failed: %v", c.Cause)
}

func (c *ContextFailure) Unwrap() error { return c.Cause }
