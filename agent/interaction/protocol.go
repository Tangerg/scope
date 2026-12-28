package interaction

import (
	"encoding/json"
	"fmt"

	"github.com/Tangerg/scope/agent/internal/jsonwire"
	"github.com/Tangerg/scope/agent/run"
	"github.com/Tangerg/scope/core/chat"
	"github.com/Tangerg/scope/core/tool"
)

type operation string

const (
	operationPrepare   operation = "prepare_context"
	operationModelCall operation = "model_call"
	operationToolCall  operation = "tool_call"
)

// operationSet tells which operations an envelope carries.
type operationSet struct{ prepare, modelCall, toolCall bool }

// sole returns the operation of a set that has exactly one, or "".
func (o operationSet) sole() operation {
	switch {
	case !jsonwire.ExactlyOne(o.prepare, o.modelCall, o.toolCall):
		return ""
	case o.prepare:
		return operationPrepare
	case o.modelCall:
		return operationModelCall
	default:
		return operationToolCall
	}
}

type effectEnvelope struct {
	Preparation *preparationDispatch `json:"prepare_context,omitzero"`
	ModelCall   *modelDispatch       `json:"model_call,omitzero"`
	ToolCall    *toolDispatch        `json:"tool_call,omitzero"`
}

func (e effectEnvelope) operation() operation {
	return operationSet{prepare: e.Preparation != nil, modelCall: e.ModelCall != nil, toolCall: e.ToolCall != nil}.sole()
}

type preparationDispatch struct {
	Sequence uint64        `json:"model_call_sequence"`
	Context  contextChange `json:"context"`
}

func (p preparationDispatch) validate() error {
	if p.Sequence == 0 {
		return fmt.Errorf("%w: model call sequence is zero", ErrInvalidProtocol)
	}
	return nil
}

type modelDispatch struct {
	ModelCallIntent
	Context contextChange `json:"context"`
}

type modelRequest struct {
	sequence uint64
	context  Input
}

func (m modelRequest) offer(d *definition, once *Input) *chat.Request {
	sent := d.offering(m.context).request(m.context.Messages)
	if once != nil {
		projected := d.output.project(*once)
		sent.Messages, sent.Options = projected.Messages, projected.Options
	}
	return sent
}

func (m modelRequest) applyPolicy(d *definition) (modelRequest, error) {
	if d.contextPolicy == nil {
		return m, nil
	}
	messages, err := d.contextPolicy(m.offer(d, nil).Clone())
	if err != nil {
		return modelRequest{}, err
	}
	if err = (Input{Messages: messages}).Validate(); err != nil {
		return modelRequest{}, err
	}
	return m.replace(d, cloneMessages(messages))
}

func (m modelRequest) replace(d *definition, messages []chat.Message) (modelRequest, error) {
	if err := chat.ValidateContextReplacement(m.context.Messages, messages, d.tools.discovery != nil); err != nil {
		return modelRequest{}, err
	}
	m.context.Messages = messages
	return m, nil
}

func (m modelRequest) accept(d *definition, record preparedRecord) (modelRequest, *Input, error) {
	prepared, err := record.resolve(m.context.Messages)
	if err != nil {
		return modelRequest{}, nil, err
	}
	retained, err := prepared.admit(d, m)
	return retained, prepared.Request, err
}

type toolDispatch struct {
	ToolCallIntent
	Resume *toolResume `json:"resume,omitzero"`
}

func (t toolDispatch) admit() (*tool.Continuation, error) {
	if err := t.validate(); err != nil {
		return nil, err
	}
	if t.ContinuationOf.Valid() != (t.Resume != nil) {
		return nil, fmt.Errorf("%w: a continuation requires the answered input of its original call", ErrInvalidProtocol)
	}
	if t.Resume == nil {
		return nil, nil
	}
	answer, err := t.Resume.InputRequest.Continuation(t.Resume.InputResponse)
	if err != nil {
		return nil, fmt.Errorf("%w: tool resume input: %w", ErrInvalidProtocol, err)
	}
	return &answer, nil
}

func (t toolDispatch) effect(tools toolManifest) (run.Effect, error) {
	return effectEnvelope{ToolCall: &t}.effect(tools.effectPolicy(t.Call.Name))
}

type toolResume struct {
	InputRequest  tool.InputRequest `json:"input_request"`
	InputResponse json.RawMessage   `json:"input_response"`
}

func (e effectEnvelope) admit() (*tool.Continuation, error) {
	switch e.operation() {
	case operationPrepare:
		return nil, e.Preparation.validate()
	case operationModelCall:
		return nil, e.ModelCall.validate()
	case operationToolCall:
		return e.ToolCall.admit()
	default:
		return nil, fmt.Errorf("%w: effect requires exactly one operation request", ErrInvalidProtocol)
	}
}

var unrepeatable = run.EffectPolicy{Replay: run.ReplayPolicyNever}

func (e effectEnvelope) effect(policy run.EffectPolicy) (run.Effect, error) {
	if _, err := e.admit(); err != nil {
		return run.Effect{}, err
	}
	payload, err := run.EncodePayload(e)
	if err != nil {
		return run.Effect{}, fmt.Errorf("%w: encode effect: %w", ErrInvalidProtocol, err)
	}
	return run.NewDispatcherEffect(payload, policy)
}

func decodeEffect(payload run.Payload) (effectEnvelope, error) {
	envelope, _, err := decodeDispatch(payload)
	return envelope, err
}

func decodeDispatch(payload run.Payload) (effectEnvelope, *tool.Continuation, error) {
	envelope, err := payload.Decode[effectEnvelope]()
	if err != nil {
		return effectEnvelope{}, nil, fmt.Errorf("%w: decode effect: %w", ErrInvalidProtocol, err)
	}
	answer, err := envelope.admit()
	if err != nil {
		return effectEnvelope{}, nil, err
	}
	return envelope, answer, nil
}
