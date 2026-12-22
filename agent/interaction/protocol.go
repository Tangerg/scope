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
	Preparation *preparationDispatch `json:"prepare_context,omitzero"`
	ModelCall   *modelDispatch       `json:"model_call,omitzero"`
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

func (t toolResume) precedes(effect run.EffectID) bool {
	return t.Reference.Valid() && effect.Valid() && t.Reference.Process == effect.Process && t.Reference.Step < effect.Step
}

// Dispatcher results exclude external guidance: only a settled Effect may
// advance the operation that emitted it.
type resultEnvelope struct {
	Prepared    *preparedRecord     `json:"prepared_context,omitzero"`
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
		return run.Effect{}, fmt.Errorf("%w: encode effect: %w", ErrInvalidProtocol, err)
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
	case operationPrepare, operationModelCall:
		// Messages and Responses admit themselves at the JSON boundary.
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

// uncertainty reads an unknown settlement of o. An interruption names its cause
// and proves nothing else.
func (o operation) uncertainty(outcome run.Settlement) (dispatchUncertainty, error) {
	if cause, interrupted := outcome.Interruption(); interrupted {
		return dispatchUncertainty{Operation: o, Diagnostic: cause.Message()}, nil
	}
	evidence, err := outcome.Payload().Decode[dispatchUncertainty]()
	if err != nil {
		return dispatchUncertainty{}, err
	}
	if evidence.Operation != o {
		return dispatchUncertainty{}, ErrInvalidProtocol
	}
	if err := evidence.validate(); err != nil {
		return dispatchUncertainty{}, err
	}
	return evidence, nil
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
