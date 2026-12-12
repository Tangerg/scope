package interaction

import (
	"encoding/json"
	"fmt"
	"slices"

	"github.com/Tangerg/scope/agent/internal/strategy/stepfail"
	"github.com/Tangerg/scope/agent/run"
	"github.com/Tangerg/scope/core/chat"
	"github.com/Tangerg/scope/core/metering"
	"github.com/Tangerg/scope/core/tool"
)

type operation string

const (
	operationPrepare   operation = "prepare_context"
	operationModelCall operation = "model_call"
	operationToolCall  operation = "tool_call"
)

// effectEnvelope carries exactly one request; the member present names its
// operation.
type effectEnvelope struct {
	Preparation *modelCall           `json:"prepare_context,omitzero"`
	ModelCall   *modelCall           `json:"model_call,omitzero"`
	ToolCall    *toolDispatchRequest `json:"tool_call,omitzero"`
}

func (e effectEnvelope) operation() operation {
	switch {
	case e.Preparation != nil && e.ModelCall == nil && e.ToolCall == nil:
		return operationPrepare
	case e.Preparation == nil && e.ModelCall != nil && e.ToolCall == nil:
		return operationModelCall
	case e.Preparation == nil && e.ModelCall == nil && e.ToolCall != nil:
		return operationToolCall
	default:
		return ""
	}
}

// modelCall keeps the retained context in Request, which later calls extend,
// and sends Sent instead when a preparation supplied this call's own request.
type modelCall struct {
	ModelCallSequence     uint64              `json:"model_call_sequence"`
	Request               Input               `json:"request"`
	Sent                  *Input              `json:"sent_request,omitzero"`
	Tools                 []tool.Definition   `json:"tools,omitempty"`
	Discovery             *chat.ToolDiscovery `json:"tool_discovery,omitzero"`
	AppliedSteerSignalIDs []run.SignalID      `json:"applied_steer_signal_ids,omitempty"`
	Annotation            run.Payload         `json:"annotation,omitzero"`
}

func (m modelCall) request() *chat.Request {
	request := m.Request.request()
	request.Tools = slices.Clone(m.Tools)
	request.Discovery = m.Discovery.Clone()
	return request
}

func (m modelCall) intent() ModelCallIntent {
	return ModelCallIntent{
		Sequence: m.ModelCallSequence, Request: m.sentRequest(),
		AppliedSteerSignalIDs: slices.Clone(m.AppliedSteerSignalIDs), Annotation: m.Annotation,
	}
}

func (m modelCall) sentRequest() *chat.Request {
	if m.Sent == nil {
		return m.request()
	}
	request := m.Sent.request()
	request.Tools = slices.Clone(m.Tools)
	request.Discovery = m.Discovery.Clone()
	return request
}

// prepared binds the outcome of a preparation to the call it prepared.
func (m modelCall) prepared(definition *definition, prepared preparedContext) (modelCall, error) {
	call, err := m.withMessages(definition, prepared.Messages)
	if err != nil {
		return modelCall{}, err
	}
	call.Sent, call.Annotation = prepared.Request, prepared.Annotation
	return call, call.validate()
}

func (m modelCall) withMessages(definition *definition, messages []chat.Message) (modelCall, error) {
	if err := chat.ValidateContextReplacement(m.Request.Messages, messages, m.Discovery != nil); err != nil {
		return modelCall{}, err
	}
	tools, err := definition.modelDefinitions(messages)
	if err != nil {
		return modelCall{}, err
	}
	m.Tools = tools
	m.Request.Messages = messages
	return m, m.validate()
}

// validate checks the request the model will receive: Input alone cannot see
// how its options bind to the advertised Tools.
func (m modelCall) validate() error {
	if m.ModelCallSequence == 0 {
		return fmt.Errorf("%w: model call sequence is zero", ErrInvalidProtocol)
	}
	request := chat.Request{Messages: m.Request.Messages, Options: m.Request.Options, Tools: m.Tools, Discovery: m.Discovery}
	if err := request.Validate(); err != nil {
		return fmt.Errorf("%w: model call request: %w", ErrInvalidProtocol, err)
	}
	if m.Sent != nil {
		sent := chat.Request{Messages: m.Sent.Messages, Options: m.Sent.Options, Tools: m.Tools, Discovery: m.Discovery}
		if err := sent.Validate(); err != nil {
			return fmt.Errorf("%w: model call sent request: %w", ErrInvalidProtocol, err)
		}
	}
	if len(m.AppliedSteerSignalIDs) > 0 {
		if err := validateSteerSignalIDs(m.AppliedSteerSignalIDs); err != nil {
			return fmt.Errorf("%w: model call applied steer SignalIDs: %w", ErrInvalidProtocol, err)
		}
	}
	return nil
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

func (t toolResume) precedes(effect run.EffectID) bool {
	return t.Reference.Valid() && effect.Valid() && t.Reference.Process == effect.Process && t.Reference.Step < effect.Step
}

// Dispatcher results exclude external guidance: only a settled Effect may
// advance the operation that emitted it.
type resultEnvelope struct {
	Prepared    *preparedContext    `json:"prepared_context,omitzero"`
	ModelResult *modelCallResult    `json:"model_result,omitzero"`
	ToolResult  *toolDispatchResult `json:"tool_result,omitzero"`
	Receipts    []metering.Receipt  `json:"usage_receipts,omitzero"`
}

// preparedContext can replace messages without changing the already bound
// tools or request options. Request carries only the messages and options of
// the call's own request; the bound Tools complete it.
type preparedContext struct {
	Messages   []chat.Message `json:"messages"`
	Request    *Input         `json:"request,omitzero"`
	Annotation run.Payload    `json:"annotation,omitzero"`
}

func (p preparedContext) validate() error {
	if len(p.Messages) == 0 {
		return fmt.Errorf("%w: prepared messages are empty", ErrInvalidProtocol)
	}
	if err := (Input{Messages: p.Messages}).Validate(); err != nil {
		return fmt.Errorf("%w: prepared context: %w", ErrInvalidProtocol, err)
	}
	if p.Request != nil {
		if err := p.Request.Validate(); err != nil {
			return fmt.Errorf("%w: prepared request: %w", ErrInvalidProtocol, err)
		}
	}
	return nil
}

// The outer Settlement owns success or failure; this payload owns only the
// completed generation.
type modelCallResult struct {
	Response *chat.Response `json:"response"`
}

func (m modelCallResult) validate() error {
	if m.Response == nil {
		return fmt.Errorf("%w: model_result requires a response", ErrInvalidProtocol)
	}
	if err := m.Response.Validate(); err != nil {
		return fmt.Errorf("%w: model_result response: %w", ErrInvalidProtocol, err)
	}

	return nil
}

func (m modelCallResult) settlement() (run.Settlement, error) {
	return resultEnvelope{ModelResult: &m}.settlement()
}

// settlement encodes a definite successful dispatcher result; every success
// the Interaction protocol records is one of these envelopes.
func (r resultEnvelope) settlement() (run.Settlement, error) {
	if err := r.validate(); err != nil {
		return run.Settlement{}, err
	}
	payload, err := run.EncodePayload(r)
	if err != nil {
		return run.Settlement{}, err
	}
	return run.NewSettlement(run.SettlementStatusSucceeded, payload)
}

type toolDispatchResult struct {
	Completion   *toolCallResult    `json:"completion,omitzero"`
	InputRequest *tool.InputRequest `json:"input_request,omitzero"`
	// The external call completed before this local projection failed. Keeping
	// both facts lets Step fail without inventing external uncertainty.
	AdvertisementFailure string `json:"advertisement_failure,omitzero"`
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
		return run.Effect{}, err
	}
	return run.NewDispatcherEffect(payload, policy)
}

func (r resultEnvelope) operation() operation {
	switch {
	case r.Prepared != nil && r.ModelResult == nil && r.ToolResult == nil:
		return operationPrepare
	case r.Prepared == nil && r.ModelResult != nil && r.ToolResult == nil:
		return operationModelCall
	case r.Prepared == nil && r.ModelResult == nil && r.ToolResult != nil:
		return operationToolCall
	default:
		return ""
	}
}

func (r resultEnvelope) validate() error {
	if err := validateReceipts(r.Receipts); err != nil {
		return err
	}
	switch r.operation() {
	case operationPrepare:
		return r.Prepared.validate()
	case operationModelCall:
		return r.ModelResult.validate()
	case operationToolCall:
		return r.ToolResult.validate()
	default:
		return fmt.Errorf("%w: result requires exactly one operation outcome", ErrInvalidProtocol)
	}
}

func (t toolDispatchResult) settlement() (run.Settlement, error) {
	return resultEnvelope{ToolResult: &t}.settlement()
}

func (t toolDispatchResult) validate() error {
	if (t.Completion == nil) == (t.InputRequest == nil) {
		return fmt.Errorf("%w: Tool dispatch requires one result or input request", ErrInvalidProtocol)
	}
	if t.AdvertisementFailure != "" && (!run.ValidDiagnostic(t.AdvertisementFailure) ||
		t.Completion == nil || t.Completion.Disposition != ResultSucceeded || t.Completion.Discovery != nil) {
		return fmt.Errorf("%w: advertisement failure requires a completed Tool and no declaration", ErrInvalidProtocol)
	}
	if t.InputRequest != nil {
		if !t.InputRequest.Valid() {
			return fmt.Errorf("%w: tool input: %w", ErrInvalidProtocol, tool.ErrInvalidInputRequest)
		}
		return nil
	}
	return t.Completion.validate()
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

func decodeResultEnvelope(payload run.Payload) (resultEnvelope, error) {
	result, err := payload.Decode[resultEnvelope]()
	if err != nil {
		return resultEnvelope{}, fmt.Errorf("%w: decode result: %w", ErrInvalidProtocol, err)
	}
	if err := result.validate(); err != nil {
		return resultEnvelope{}, err
	}
	return result, nil
}

// failedSettlement settles a dispatcher Effect the Interaction protocol
// itself rejects: a malformed Effect or an unconfigured collaborator.
func failedSettlement(cause error) (run.Settlement, error) {
	return stepfail.Settlement(FailureDispatchRejected.Kind(), FailureDispatchRejected.Code(), cause.Error())
}

// Failure owns the classification. Its optional payload contains only work
// observed before that failure, including calls made by middleware.
type failureEvidence struct {
	Response *chat.Response     `json:"response,omitzero"`
	Receipts []metering.Receipt `json:"usage_receipts,omitzero"`
}

func (f failureEvidence) confirmsExecution() bool {
	if f.Response != nil {
		return true
	}
	for _, receipt := range f.Receipts {
		if receipt.Tokens != nil && receipt.Tokens.TotalTokens() > 0 {
			return true
		}
	}
	return false
}

func (f failureEvidence) validate(class run.FailureClassification) error {
	if class == FailureModelNotExecuted && f.confirmsExecution() {
		return ErrInvalidProtocol
	}
	if f.Response != nil {
		if class != FailureModelFailed {
			return ErrInvalidProtocol
		}
		if err := f.Response.Validate(); err != nil {
			return err
		}
	}
	return validateReceipts(f.Receipts)
}

func (f failureEvidence) settlement(class run.FailureClassification, diagnostic string) (run.Settlement, error) {
	if err := f.validate(class); err != nil {
		return run.Settlement{}, err
	}
	failure, err := run.NewFailure(class.Kind(), class.Code(), diagnostic)
	if err != nil {
		return run.Settlement{}, err
	}
	var payload run.Payload
	if f.Response != nil || len(f.Receipts) > 0 {
		payload, err = run.EncodePayload(f)
		if err != nil {
			return run.Settlement{}, err
		}
	}
	return run.NewFailedSettlement(failure, payload)
}

func (o operation) failedEvidence(outcome run.Settlement) (failureEvidence, error) {
	failure, _ := outcome.Failure()
	class := failure.Classification()
	if o != operationModelCall && (class == FailureModelFailed || class == FailureModelNotExecuted) {
		return failureEvidence{}, ErrInvalidProtocol
	}
	if !outcome.Payload().Valid() {
		return failureEvidence{}, nil
	}
	details, err := outcome.Payload().Decode[failureEvidence]()
	if err != nil {
		return failureEvidence{}, err
	}
	if details.Response == nil && len(details.Receipts) == 0 {
		return failureEvidence{}, ErrInvalidProtocol
	}
	return details, details.validate(class)
}

// decodeResult admits a successful result only for the operation that issued it.
func (o operation) decodeResult(payload run.Payload) (resultEnvelope, error) {
	result, err := decodeResultEnvelope(payload)
	if err != nil {
		return resultEnvelope{}, err
	}
	if actual := result.operation(); actual != o {
		return resultEnvelope{}, fmt.Errorf("%w: %w: got %q for %q", ErrInvalidProtocol, ErrInvalidResult, actual, o)
	}
	return result, nil
}
