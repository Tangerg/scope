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

// soleOperation names the one member an envelope holds, or none when it holds
// several or no member at all.
func soleOperation(prepare, model, call bool) operation {
	switch {
	case !jsonwire.ExactlyOne(prepare, model, call):
		return ""
	case prepare:
		return operationPrepare
	case model:
		return operationModelCall
	default:
		return operationToolCall
	}
}

// effectEnvelope carries exactly one request; the member present names its
// operation.
type effectEnvelope struct {
	Preparation *preparationDispatch `json:"prepare_context,omitzero"`
	ModelCall   *modelDispatch       `json:"model_call,omitzero"`
	ToolCall    *toolDispatchRequest `json:"tool_call,omitzero"`
}

func (e effectEnvelope) operation() operation {
	return soleOperation(e.Preparation != nil, e.ModelCall != nil, e.ToolCall != nil)
}

// The payloads below record a change to the conversation. The Dispatcher
// receives the conversation itself as the Effect's operand.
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

// modelRequest is the retained conversation at one model call. It is the
// immutable operand of a preparation.
type modelRequest struct {
	sequence uint64
	context  workingContext
}

// offer is the request m sends. A one-time input inherits the retained
// conversation's tool offering and output binding.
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
	current, err := m.context.replace(d.tools, cloneMessages(messages))
	if err != nil {
		return modelRequest{}, err
	}
	m.context = current
	return m, nil
}

// accept applies a settled preparation and returns its one-time input, if any.
func (m modelRequest) accept(d *definition, record preparedRecord) (modelRequest, *Input, error) {
	prepared, err := record.resolve(m.context.Messages)
	if err != nil {
		return modelRequest{}, nil, err
	}
	retained, err := prepared.admit(d, m)
	return retained, prepared.Request, err
}

// toolDispatchRequest carries the model's call; the model owns its ID and name,
// and the EffectID owns execution correlation.
type toolDispatchRequest struct {
	Call   chat.ToolCall `json:"call"`
	Resume *toolResume   `json:"resume,omitzero"`
}

func (t toolDispatchRequest) admit() (*tool.Continuation, error) {
	if err := t.Call.Validate(); err != nil {
		return nil, fmt.Errorf("%w: tool_call: %w", ErrInvalidProtocol, err)
	}
	if t.Resume == nil {
		return nil, nil
	}
	if !t.Resume.Reference.Valid() {
		return nil, fmt.Errorf("%w: tool resume input: %w", ErrInvalidProtocol, tool.ErrInvalidInputRequest)
	}
	answer, err := t.Resume.InputRequest.Continuation(t.Resume.InputResponse)
	if err != nil {
		return nil, fmt.Errorf("%w: tool resume input: %w", ErrInvalidProtocol, err)
	}
	return &answer, nil
}

// effect declares the call under the policy of the Tool it names.
func (t toolDispatchRequest) effect(tools toolManifest) (run.Effect, error) {
	return effectEnvelope{ToolCall: &t}.effect(tools.effectPolicy(t.Call.Name))
}

// toolResume continues the Tool with the input it requested, carrying the
// originating request and the response delivered to it.
type toolResume struct {
	InputRequest  tool.InputRequest `json:"input_request"`
	Reference     run.EffectID      `json:"reference"`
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

// unrepeatable is the policy of a model call and a context preparation: each is
// an external operation whose output and cost recovery cannot reproduce.
var unrepeatable = run.EffectPolicy{Replay: run.ReplayPolicyNever}

// effect admits an envelope by the rule set the decode path also enforces, so
// the Execution can never emit an Effect its Dispatcher would reject.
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

// Dispatch consumes the validated continuation directly. Observers must
// reject the same invalid answers even when they need only the call identity.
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
