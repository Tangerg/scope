package interaction

import (
	"errors"
	"fmt"

	"github.com/Tangerg/scope/agent/run"
	"github.com/Tangerg/scope/core/chat"
	"github.com/Tangerg/scope/core/invocation"
	"github.com/Tangerg/scope/core/metering"
	"github.com/Tangerg/scope/core/tool"
)

// resultEnvelope is the payload of a successful settlement: exactly one result
// and the auxiliary calls made for it. It never carries external guidance,
// because only a settled Effect may advance the operation that emitted it.
type resultEnvelope struct {
	Prepared    *preparedRecord     `json:"prepared_context,omitzero"`
	ModelResult *chat.Response      `json:"model_result,omitzero"`
	ToolResult  *toolDispatchResult `json:"tool_result,omitzero"`
	Receipts    []metering.Receipt  `json:"usage_receipts,omitzero"`
}

func (r resultEnvelope) operation() operation {
	return soleOperation(r.Prepared != nil, r.ModelResult != nil, r.ToolResult != nil)
}

func (r resultEnvelope) validate() error {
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

func (r resultEnvelope) settlement() (run.Settlement, error) {
	if err := r.validate(); err != nil {
		return run.Settlement{}, err
	}
	payload, err := run.EncodePayload(r)
	if err != nil {
		return run.Settlement{}, fmt.Errorf("%w: encode result: %w", ErrInvalidProtocol, err)
	}
	return run.NewSettlement(run.SettlementStatusSucceeded, payload)
}

// observedWork is what an attempt without a result is known to have done: the
// generation it completed, the output its Tool could not confirm, and the
// auxiliary calls it made. A definite failure carries it as its payload.
type observedWork struct {
	Response *chat.Response     `json:"response,omitzero"`
	Evidence *tool.Output       `json:"evidence,omitzero"`
	Receipts []metering.Receipt `json:"usage_receipts,omitzero"`
}

func (o observedWork) empty() bool {
	return o.Response == nil && o.Evidence == nil && len(o.Receipts) == 0
}

func (o observedWork) confirmsExecution() bool {
	if o.Response != nil || o.Evidence != nil {
		return true
	}
	for _, receipt := range o.Receipts {
		if known, _ := receipt.Counts.Total(); known > 0 {
			return true
		}
	}
	return false
}

// uncertainty is the payload of an unknown settlement that observed some work.
// With nothing observed the outcome is only an interruption, which the Runtime
// records from the dispatch error.
type uncertainty struct {
	Operation  operation `json:"operation"`
	Diagnostic string    `json:"diagnostic"`
	observedWork
}

// attempt is one settlement read back: the result of a success, the failure of
// a definite end, and in every case the work that is known to have happened.
type attempt struct {
	observedWork
	result     resultEnvelope
	failure    run.Failure
	diagnostic string
}

func (a attempt) modelOutcome() ModelOutcome {
	switch {
	case a.result.ModelResult != nil:
		return ModelOutcomeSucceeded
	case !a.failure.Valid():
		return ModelOutcomeUnknown
	case a.failure.Classification() == FailureModelNotExecuted:
		return ModelOutcomeNotExecuted
	default:
		return ModelOutcomeFailed
	}
}

func (a attempt) toolOutcome() ToolOutcome {
	switch result := a.result.ToolResult; {
	case a.failure.Valid():
		return ToolOutcomeDispatchFailed
	case result == nil:
		return ToolOutcomeUnknown
	case result.Completion == nil:
		return ToolOutcomeInputRequired
	default:
		return ToolOutcome(result.Completion.Disposition)
	}
}

// admits reports whether an attempt at o can end under class with this work
// observed. The zero class stands for an unknown outcome.
func (o operation) admits(class run.FailureClassification, observed observedWork) error {
	modelClass := class == FailureModelFailed || class == FailureModelNotExecuted
	switch {
	case modelClass && o != operationModelCall,
		observed.Evidence != nil && o != operationToolCall,
		observed.Response != nil && (o != operationModelCall || class.Valid() && class != FailureModelFailed),
		class == FailureModelNotExecuted && observed.confirmsExecution():
		return ErrInvalidProtocol
	default:
		return validateReceiptOrder(observed.Receipts)
	}
}

// classify returns the failure that cause establishes for o, or the zero class
// when it leaves the outcome unknown. A Tool reports its definite failures as
// results, so an error from one never establishes any.
func (o operation) classify(cause error) run.FailureClassification {
	kind := invocation.ClassifyFailure(cause)
	switch {
	case kind == invocation.FailureUnknown || o == operationToolCall:
		return run.FailureClassification{}
	case o == operationPrepare:
		return FailureContextRejected
	case kind == invocation.FailureNotExecuted:
		return FailureModelNotExecuted
	default:
		return FailureModelFailed
	}
}

// settleFailure records an attempt that returned cause instead of a result. An
// unknown outcome with nothing observed is the Runtime's fact to record, so
// cause is returned to it.
func (o operation) settleFailure(class run.FailureClassification, cause error, observed observedWork) (run.Settlement, error) {
	if !class.Valid() && observed.empty() {
		return run.Settlement{}, cause
	}
	settled, err := o.encodeFailure(class, cause, observed)
	if err != nil {
		return run.Settlement{}, errors.Join(err, cause)
	}
	return settled, nil
}

func (o operation) encodeFailure(class run.FailureClassification, cause error, observed observedWork) (run.Settlement, error) {
	if err := o.admits(class, observed); err != nil {
		return run.Settlement{}, err
	}
	if !class.Valid() {
		payload, err := run.EncodePayload(uncertainty{Operation: o, Diagnostic: run.NormalizeDiagnostic(cause.Error()), observedWork: observed})
		if err != nil {
			return run.Settlement{}, err
		}
		return run.NewSettlement(run.SettlementStatusUnknown, payload)
	}
	var details run.Payload
	if !observed.empty() {
		var err error
		if details, err = run.EncodePayload(observed); err != nil {
			return run.Settlement{}, err
		}
	}
	return run.NewFailedSettlement(class.Failure(cause.Error()), details)
}

// read admits a settlement only for the operation that issued it.
func (o operation) read(settled run.Settlement) (attempt, error) {
	switch settled.Status() {
	case run.SettlementStatusSucceeded:
		result, err := o.readResult(settled.Payload())
		return attempt{result: result, observedWork: observedWork{Response: result.ModelResult, Receipts: result.Receipts}}, err
	case run.SettlementStatusFailed:
		return o.readFailure(settled)
	case run.SettlementStatusUnknown:
		return o.readUnknown(settled)
	default:
		return attempt{}, ErrInvalidProtocol
	}
}

func (o operation) readResult(payload run.Payload) (resultEnvelope, error) {
	result, err := payload.Decode[resultEnvelope]()
	if err != nil {
		return resultEnvelope{}, fmt.Errorf("%w: decode result: %w", ErrInvalidProtocol, err)
	}
	if err := result.validate(); err != nil {
		return resultEnvelope{}, err
	}
	if actual := result.operation(); actual != o {
		return resultEnvelope{}, fmt.Errorf("%w: %w: got %q for %q", ErrInvalidProtocol, ErrInvalidResult, actual, o)
	}
	return result, nil
}

func (o operation) readFailure(settled run.Settlement) (attempt, error) {
	failure, _ := settled.Failure()
	var observed observedWork
	if settled.Payload().Valid() {
		var err error
		if observed, err = settled.Payload().Decode[observedWork](); err != nil {
			return attempt{}, err
		}
		if observed.empty() {
			return attempt{}, ErrInvalidProtocol
		}
	}
	if err := o.admits(failure.Classification(), observed); err != nil {
		return attempt{}, err
	}
	return attempt{failure: failure, diagnostic: failure.Message(), observedWork: observed}, nil
}

func (o operation) readUnknown(settled run.Settlement) (attempt, error) {
	if cause, interrupted := settled.Interruption(); interrupted {
		return attempt{diagnostic: cause.Message()}, nil
	}
	unknown, err := settled.Payload().Decode[uncertainty]()
	if err != nil {
		return attempt{}, err
	}
	if unknown.Operation != o || unknown.empty() || !run.ValidDiagnostic(unknown.Diagnostic) {
		return attempt{}, ErrInvalidProtocol
	}
	if err := o.admits(run.FailureClassification{}, unknown.observedWork); err != nil {
		return attempt{}, err
	}
	return attempt{diagnostic: unknown.Diagnostic, observedWork: unknown.observedWork}, nil
}

// failedSettlement settles a dispatcher Effect the Interaction protocol
// itself rejects: a malformed Effect or an unconfigured collaborator.
func failedSettlement(cause error) (run.Settlement, error) {
	return run.NewFailedSettlement(FailureDispatchRejected.Failure(cause.Error()), run.Payload{})
}
