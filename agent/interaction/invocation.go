package interaction

import (
	"context"
	"fmt"
	"slices"

	"github.com/Tangerg/scope/agent/run"
	"github.com/Tangerg/scope/core/chat"
	"github.com/Tangerg/scope/core/tool"
)

// Each dispatch masks the enclosing interaction, including during preparation.
type invocationKey struct{}

// ModelInvocation identifies the committed Effect behind a model call.
type ModelInvocation struct {
	Effect  run.EffectRequest
	intent  ModelCallIntent
	request *chat.Request
}

// ModelInvocationFromContext returns the interaction dispatch enclosing a model
// call or stream. The context carries provenance, never authority to settle it.
func ModelInvocationFromContext(ctx context.Context) (ModelInvocation, bool) {
	current, ok := ctx.Value(invocationKey{}).(ModelInvocation)
	return current, ok
}

// Intent returns the committed identity of the call.
func (m ModelInvocation) Intent() ModelCallIntent {
	intent := m.intent
	intent.AppliedSteerSignalIDs = slices.Clone(intent.AppliedSteerSignalIDs)
	return intent
}

// Request returns the request the Interaction sent, independent of changes a
// model decorator makes to its own input. It is nil for an unbound invocation.
func (m ModelInvocation) Request() *chat.Request { return m.request.Clone() }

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
	id        run.EffectID
	reference run.EffectID
	epoch     run.Epoch
	program   run.ProgramRef
	call      chat.ToolCall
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
		return ToolInvocation{}, fmt.Errorf("%w: tool attribution requires a tool effect", ErrInvalidProtocol)
	}
	return newToolInvocation(request, *envelope.ToolCall)
}

func newToolInvocation(request run.EffectRequest, call toolDispatchRequest) (ToolInvocation, error) {
	reference := request.ID()
	if call.Resume != nil {
		if !call.Resume.Reference.Precedes(request.ID()) {
			return ToolInvocation{}, ErrInvalidProtocol
		}
		reference = call.Resume.Reference
	}
	return ToolInvocation{
		id: request.ID(), reference: reference, epoch: request.Epoch(),
		program: request.ProgramRef(), call: call.Call,
	}, nil
}

func (t ToolInvocation) ProcessID() run.ProcessID   { return t.id.Process }
func (t ToolInvocation) Epoch() run.Epoch           { return t.epoch }
func (t ToolInvocation) ProgramRef() run.ProgramRef { return t.program }
func (t ToolInvocation) EffectID() run.EffectID     { return t.id }
func (t ToolInvocation) ToolCall() chat.ToolCall    { return t.call }

// Reference is the Effect that started the logical call.
func (t ToolInvocation) Reference() run.EffectID { return t.reference }

// IdempotencyKey is the key the Tool receives in its Admission. Hosts use it to
// find the external record of a call whose outcome the runtime cannot know.
// It digests the call's Reference so a Tool forwarding it to a third party
// discloses no process path or step.
func (t ToolInvocation) IdempotencyKey() tool.IdempotencyKey { return idempotencyKey(t.Reference()) }

func idempotencyKey(reference run.EffectID) tool.IdempotencyKey {
	return tool.IdempotencyKey(run.ComputeDigest([]byte(reference.String())).String())
}

func (t ToolInvocation) Valid() bool { return t.id.Valid() }
