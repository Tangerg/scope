package interaction

import (
	"context"
	"fmt"
	"slices"

	"github.com/Tangerg/scope/agent/run"
	"github.com/Tangerg/scope/core/chat"
	"github.com/Tangerg/scope/core/tool"
)

type invocationKey struct{}

// ModelInvocation identifies the committed Effect behind a model call.
type ModelInvocation struct {
	Effect run.EffectRequest
	intent ModelCallIntent
	sent   modelOperand
}

// ModelInvocationFromContext returns the interaction dispatch enclosing a model
// call or stream. The context carries provenance, never authority to settle it.
func ModelInvocationFromContext(ctx context.Context) (ModelInvocation, bool) {
	current, ok := ctx.Value(invocationKey{}).(ModelInvocation)
	return current, ok
}

// Intent returns the committed identity of the call.
func (m ModelInvocation) Intent() ModelCallIntent { return m.intent }

// Request returns the request the Interaction sent, independent of changes a
// model decorator makes to its own input. It is nil for an unbound invocation.
func (m ModelInvocation) Request() *chat.Request { return m.sent.request.Clone() }

// Steers identifies the steering Signals whose messages this call is the first
// to carry, in the order it carries them.
func (m ModelInvocation) Steers() []run.SignalID { return slices.Clone(m.sent.steers) }

// ToolInvocationFromContext returns the enclosing interaction Tool dispatch.
// For reconciliation outside the callback, use [ToolInvocationFromRequest].
func ToolInvocationFromContext(ctx context.Context) (ToolInvocation, bool) {
	current, ok := ctx.Value(invocationKey{}).(ToolInvocation)
	return current, ok
}

// ToolInvocation is the durable identity of one tool call Effect. A resumed
// call keeps the identity of the Effect that first requested input, so every
// continuation of one logical call shares its idempotency key.
type ToolInvocation struct {
	// Effect is the request this attempt dispatches.
	Effect run.EffectRequest
	intent ToolCallIntent
}

func ToolInvocationFromRequest(request run.EffectRequest) (ToolInvocation, error) {
	if !request.Valid() {
		return ToolInvocation{}, ErrInvalidProtocol
	}
	envelope, err := decodeEffect(request.Effect().Payload())
	if err != nil {
		return ToolInvocation{}, err
	}
	if envelope.ToolCall == nil {
		return ToolInvocation{}, fmt.Errorf("%w: a tool invocation requires a tool Effect", ErrInvalidProtocol)
	}
	return newToolInvocation(request, envelope.ToolCall.ToolCallIntent)
}

func newToolInvocation(request run.EffectRequest, intent ToolCallIntent) (ToolInvocation, error) {
	if intent.ContinuationOf.Valid() && !intent.ContinuationOf.Precedes(request.ID()) {
		return ToolInvocation{}, ErrInvalidProtocol
	}
	return ToolInvocation{Effect: request, intent: intent}, nil
}

// ModelCallSequence and ToolCallIndex are the place of the call in the model
// responses of its process.
func (t ToolInvocation) ModelCallSequence() uint64 { return t.intent.ModelCallSequence }

func (t ToolInvocation) ToolCallIndex() uint32 { return t.intent.ToolCallIndex }

func (t ToolInvocation) ToolCall() chat.ToolCall { return t.intent.Call }

// Reference is the Effect that started the logical call.
func (t ToolInvocation) Reference() run.EffectID {
	if t.intent.ContinuationOf.Valid() {
		return t.intent.ContinuationOf
	}
	return t.Effect.ID()
}

// IdempotencyKey is the key the Tool receives in its Admission. Hosts use it to
// find the external record of a call whose outcome the runtime cannot know.
// It digests the call's Reference so a Tool forwarding it to a third party
// discloses no process path or step.
func (t ToolInvocation) IdempotencyKey() tool.IdempotencyKey { return idempotencyKey(t.Reference()) }

func idempotencyKey(reference run.EffectID) tool.IdempotencyKey {
	return tool.IdempotencyKey(run.ComputeDigest([]byte(reference.String())).String())
}

func (t ToolInvocation) Valid() bool { return t.Effect.Valid() }
