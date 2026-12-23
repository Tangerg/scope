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

// ModelInvocation identifies the Effect behind a model call.
type ModelInvocation struct {
	Effect run.EffectRequest
	intent ModelCallIntent
	sent   modelOperand
}

// ModelInvocationFromContext returns the invocation in the context of a
// chat.Model or chat.Streamer call.
func ModelInvocationFromContext(ctx context.Context) (ModelInvocation, bool) {
	current, ok := ctx.Value(invocationKey{}).(ModelInvocation)
	return current, ok
}

func (m ModelInvocation) Intent() ModelCallIntent { return m.intent }

// Request returns a copy of the request the Interaction sent, before a model
// decorator changed it. It is nil for the zero ModelInvocation.
func (m ModelInvocation) Request() *chat.Request { return m.sent.request.Clone() }

// Steers returns the steering Signals whose messages this call is the first to
// carry, in the order it carries them.
func (m ModelInvocation) Steers() []run.SignalID { return slices.Clone(m.sent.steers) }

// ToolInvocationFromContext returns the invocation in the context of a Tool
// call. Outside that call, use [ToolInvocationFromRequest].
func ToolInvocationFromContext(ctx context.Context) (ToolInvocation, bool) {
	current, ok := ctx.Value(invocationKey{}).(ToolInvocation)
	return current, ok
}

// ToolInvocation identifies one attempt at a tool call. The continuations of a
// call that asked for input share its Reference and IdempotencyKey.
type ToolInvocation struct {
	// Effect is the request of this attempt.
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

// ModelCallSequence and ToolCallIndex locate the call in the model responses of
// its process.
func (t ToolInvocation) ModelCallSequence() uint64 { return t.intent.ModelCallSequence }

func (t ToolInvocation) ToolCallIndex() uint32 { return t.intent.ToolCallIndex }

func (t ToolInvocation) ToolCall() chat.ToolCall { return t.intent.Call }

// Reference is the Effect that started the call.
func (t ToolInvocation) Reference() run.EffectID {
	if t.intent.ContinuationOf.Valid() {
		return t.intent.ContinuationOf
	}
	return t.Effect.ID()
}

// IdempotencyKey is the key the Tool receives in its Admission. It is a digest
// of Reference, so it tells a third party nothing about the process.
func (t ToolInvocation) IdempotencyKey() tool.IdempotencyKey { return idempotencyKey(t.Reference()) }

func idempotencyKey(reference run.EffectID) tool.IdempotencyKey {
	return tool.IdempotencyKey(run.ComputeDigest([]byte(reference.String())).String())
}

func (t ToolInvocation) Valid() bool { return t.Effect.Valid() }
