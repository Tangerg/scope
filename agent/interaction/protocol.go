package interaction

import (
	"encoding/json"
	"fmt"

	"github.com/Tangerg/scope/agent/internal/strategy/stepfail"
	"github.com/Tangerg/scope/agent/run"
	"github.com/Tangerg/scope/core/chat"
	"github.com/Tangerg/scope/core/invocation"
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
	Preparation *modelRequest        `json:"prepare_context,omitzero"`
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

type modelRequest struct {
	ModelCallSequence uint64         `json:"model_call_sequence"`
	Request           workingContext `json:"request"`
}

func (m modelRequest) offer(d *definition, prepared *PreparedContext) modelCall {
	call := modelCall{modelRequest: m, Tools: d.modelDefinitions(m.Request.visible), Discovery: d.tools.discovery}
	if prepared != nil {
		call.Annotation = prepared.Annotation
		if prepared.Request != nil {
			call.Sent = new(d.output.project(*prepared.Request))
			return call
		}
	}
	call.Request.Input = d.output.project(m.Request.Input)
	return call
}

func (m modelRequest) applyPolicy(d *definition) (modelRequest, error) {
	if d.contextPolicy == nil {
		return m, nil
	}
	messages, err := d.contextPolicy(m.offer(d, nil).request())
	if err != nil {
		return modelRequest{}, err
	}
	if err = (Input{Messages: messages}).Validate(); err != nil {
		return modelRequest{}, err
	}
	current, err := m.Request.replace(d.tools, cloneMessages(messages))
	if err != nil {
		return modelRequest{}, err
	}
	m.Request = current
	return m, nil
}

func (m modelRequest) validate() error {
	if m.ModelCallSequence == 0 {
		return fmt.Errorf("%w: model call sequence is zero", ErrInvalidProtocol)
	}
	if err := m.Request.Validate(); err != nil {
		return fmt.Errorf("%w: model call request: %w", ErrInvalidProtocol, err)
	}
	return nil
}

// Only a model dispatch can carry the outcome of a preparation. The
// retained request drives subsequent turns, even when Sent is present.
type modelCall struct {
	modelRequest
	Tools                 []tool.Definition   `json:"tools,omitempty"`
	Discovery             *chat.ToolDiscovery `json:"tool_discovery,omitzero"`
	AppliedSteerSignalIDs []run.SignalID      `json:"applied_steer_signal_ids,omitempty"`
	Sent                  *Input              `json:"sent_request,omitzero"`
	Annotation            run.Payload         `json:"annotation,omitzero"`
}

// The conversation, tool declarations and options are borrowed until a
// callback needs a mutable request or a decoded intent transfers ownership.
func (m modelCall) view() *chat.Request {
	input := m.Request.Input
	if m.Sent != nil {
		input = *m.Sent
	}
	request := input.view()
	request.Tools = m.Tools
	request.Discovery = m.Discovery
	return request
}

func (m modelCall) intent() ModelCallIntent {
	return ModelCallIntent{
		Sequence: m.ModelCallSequence, Request: m.view(),
		AppliedSteerSignalIDs: m.AppliedSteerSignalIDs, Annotation: m.Annotation,
	}
}

func (m modelCall) request() *chat.Request {
	return m.view().Clone()
}

func (m modelCall) validate() error {
	if err := m.modelRequest.validate(); err != nil {
		return err
	}
	if err := m.Discovery.ValidateFor(m.Tools); err != nil {
		return fmt.Errorf("%w: model call tools: %w", ErrInvalidProtocol, err)
	}
	if len(m.AppliedSteerSignalIDs) > 0 {
		if err := validateSteerSignalIDs(m.AppliedSteerSignalIDs); err != nil {
			return fmt.Errorf("%w: model call applied steer SignalIDs: %w", ErrInvalidProtocol, err)
		}
	}
	if m.Sent == nil {
		return nil
	}
	if err := m.Sent.Validate(); err != nil {
		return fmt.Errorf("%w: model call sent request: %w", ErrInvalidProtocol, err)
	}
	if err := chat.ValidateContextReplacement(m.Request.Messages, m.Sent.Messages, m.Discovery != nil); err != nil {
		return fmt.Errorf("%w: model call sent request: %w", ErrInvalidProtocol, err)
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
	Prepared    *PreparedContext    `json:"prepared_context,omitzero"`
	ModelResult *chat.Response      `json:"model_result,omitzero"`
	ToolResult  *toolDispatchResult `json:"tool_result,omitzero"`
	Receipts    []metering.Receipt  `json:"usage_receipts,omitzero"`
}

// settlement encodes a definite successful dispatcher result; every success
// the Interaction protocol records is one of these envelopes.
func (r resultEnvelope) settlement() (run.Settlement, error) {
	if err := r.validateEnvelope(); err != nil {
		return run.Settlement{}, err
	}
	payload, err := run.EncodePayload(r)
	if err != nil {
		return run.Settlement{}, fmt.Errorf("%w: encode result: %w", ErrInvalidProtocol, err)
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

func (r resultEnvelope) validateEnvelope() error {
	if err := validateReceiptOrder(r.Receipts); err != nil {
		return err
	}
	switch r.operation() {
	case operationPrepare:
		return r.Prepared.validate()
	case operationModelCall:
		// Response admits the generation at the JSON boundary in both directions.
		return nil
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
	if err := result.validateEnvelope(); err != nil {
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
		if known, _ := receipt.Counts.Total(); known > 0 {
			return true
		}
	}
	return false
}

func (f failureEvidence) reconcile(cause error) error {
	if cause != nil && f.confirmsExecution() {
		return invocation.OutputObserved.Reconcile(cause)
	}
	return cause
}

func (f failureEvidence) validate(class run.FailureClassification) error {
	if class == FailureModelNotExecuted && f.confirmsExecution() {
		return ErrInvalidProtocol
	}
	if f.Response != nil && class != FailureModelFailed {
		return ErrInvalidProtocol
	}
	return validateReceiptOrder(f.Receipts)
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
	if err = details.validate(class); err != nil {
		return failureEvidence{}, err
	}
	return details, nil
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
