package interaction

import (
	"bytes"
	"context"
	jsonv2 "encoding/json/v2"
	"fmt"

	"github.com/samber/lo"

	"github.com/Tangerg/scope/agent/run"
	"github.com/Tangerg/scope/core/chat"
	"github.com/Tangerg/scope/core/tool"
)

// ContextPolicy rewrites the retained context before each model call from the
// request that call would send, Tool definitions included, and returns the
// replacement messages. It runs inside the Step and is replayed on recovery,
// so it must be deterministic and bounded, perform no I/O, and neither mutate
// nor retain request. Revision covers it. Use ContextPreparer for retrieval or
// model-based summaries.
type ContextPolicy func(request *chat.Request) ([]chat.Message, error)

// ContextInvocation identifies preparation for a model call. Its Effect is the
// preparation's own logical operation, not the subsequent model operation; its
// Epoch fences the external writes of a superseded writer.
type ContextInvocation struct {
	Effect   run.EffectRequest
	Sequence uint64

	preparation *modelCall
	definition  *definition
}

// RequestWithMessages projects the request the bound Interaction would send
// after a replacement. Removing a portable discovery also removes the tools
// it disclosed. The returned request is independent of the invocation.
func (c ContextInvocation) RequestWithMessages(messages []chat.Message) (*chat.Request, error) {
	if c.preparation == nil || c.definition == nil {
		return nil, fmt.Errorf("%w: a bound context preparation is required", ErrInvalidProtocol)
	}
	call, err := c.preparation.withMessages(c.definition, messages)
	if err != nil {
		return nil, err
	}
	return call.request(), nil
}

// PreparedContext is what one context preparation commits for its model call.
type PreparedContext struct {
	// Messages replaces the retained context that later model calls extend.
	Messages []chat.Message
	// Request, when set, is what this model call sends instead of the retained
	// context, such as context that belongs to this call only. It must offer
	// exactly the Tools, discovery and Tool choice of the retained request.
	Request *chat.Request
	// Annotation is opaque Host data committed with the preparation and
	// exposed on the intent of the model call it prepared.
	Annotation run.Payload
}

// wire admits p as the settlement of the call the preparation bound.
func (p PreparedContext) wire(definition *definition, preparation *modelCall) (preparedContext, error) {
	prepared := preparedContext{Messages: p.Messages, Annotation: p.Annotation}
	if p.Request == nil {
		return prepared, nil
	}
	retained, err := preparation.withMessages(definition, p.Messages)
	if err != nil {
		return preparedContext{}, err
	}
	same, err := sameToolOffer(retained.request(), p.Request)
	if err != nil {
		return preparedContext{}, err
	}
	if !same {
		return preparedContext{}, fmt.Errorf("%w: prepared request changes the Tools the retained request offers", ErrInvalidProtocol)
	}
	prepared.Request = &Input{Messages: p.Request.Messages, Options: p.Request.Options}
	return prepared, nil
}

func sameToolOffer(left, right *chat.Request) (bool, error) {
	type offer struct {
		Tools     []tool.Definition   `json:"tools"`
		Discovery *chat.ToolDiscovery `json:"discovery"`
		Choice    *chat.ToolChoice    `json:"choice"`
	}
	encoded := make([][]byte, 2)
	for index, request := range []*chat.Request{left, right} {
		value, err := jsonv2.Marshal(offer{Tools: request.Tools, Discovery: request.Discovery, Choice: request.ToolChoice}, jsonv2.Deterministic(true))
		if err != nil {
			return false, err
		}
		encoded[index] = value
	}
	return bytes.Equal(encoded[0], encoded[1]), nil
}

// ContextPreparer rewrites the retained context through external work, such as
// a model summary, as its own recorded Effect before a model call. Steering
// received during preparation revises the input. The same model-call sequence
// can then have a new preparation Effect with a different identity.
type ContextPreparer interface {
	// PreparationTrigger returns the predicate deciding, before each model
	// call, whether PrepareContext runs. It receives the call's sequence and
	// the request the call would send. Compile reads it once; the predicate
	// then runs inside the Step and is replayed on recovery, so it must be
	// deterministic and bounded, neither mutate nor retain its arguments, and
	// capture neither the preparer nor any backend. Nil is a configuration
	// error. Revision covers it.
	PreparationTrigger() func(sequence uint64, request *chat.Request) bool

	// PrepareContext returns the complete replacement message sequence and,
	// optionally, the request this call sends. It runs only when the trigger
	// holds, as an Effect recorded once. An error leaves the Effect Unknown
	// unless it is a ContextFailure proving a definite outcome.
	PrepareContext(ctx context.Context, invocation ContextInvocation, request *chat.Request) (PreparedContext, error)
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
