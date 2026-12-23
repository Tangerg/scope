package run

import (
	"encoding/json/jsontext"
	"errors"
	"fmt"

	"github.com/Tangerg/scope/agent/internal/enum"
	"github.com/Tangerg/scope/jsonschema/jsoncodec"
)

const maxTerminationReasonBytes = 4096

var ErrInvalidTermination = errors.New("run: invalid termination")

type TerminationCause string

const (
	TerminationCauseInvalid            TerminationCause = ""
	TerminationCauseCompletion         TerminationCause = "completion"
	TerminationCauseKill               TerminationCause = "kill"
	TerminationCauseParentDeadline     TerminationCause = "parent_deadline"
	TerminationCauseHostDeadline       TerminationCause = "host_deadline"
	TerminationCauseParentCancellation TerminationCause = "parent_cancellation"
	TerminationCauseHostCancellation   TerminationCause = "host_cancellation"
	TerminationCauseExecutionFailure   TerminationCause = "execution_failure"
	TerminationCauseContractFailure    TerminationCause = "contract_failure"
	TerminationCauseExternalFailure    TerminationCause = "external_failure"
	TerminationCausePanic              TerminationCause = "panic"
)

func (t TerminationCause) Valid() bool { return t.status() != StatusInvalid }

func (t TerminationCause) String() string { return enum.String(t) }

func (t TerminationCause) status() Status {
	switch t {
	case TerminationCauseCompletion:
		return StatusCompleted
	case TerminationCauseKill:
		return StatusKilled
	case TerminationCauseParentDeadline, TerminationCauseHostDeadline:
		return StatusTimedOut
	case TerminationCauseParentCancellation, TerminationCauseHostCancellation:
		return StatusCanceled
	case TerminationCauseExecutionFailure, TerminationCauseContractFailure,
		TerminationCauseExternalFailure, TerminationCausePanic:
		return StatusFailed
	default:
		return StatusInvalid
	}
}

// Termination is how a process ended: with an Output, a Failure, or the Reason
// of whoever ended it. Only the Runtime creates one.
type Termination struct {
	correlationID string
	cause         TerminationCause
	reason        string
	failure       Failure
	output        Payload
}

// ValidTerminationReason reports whether [Handle.Cancel] and [Handle.Kill]
// accept reason.
func ValidTerminationReason(reason string) bool {
	return validBoundedText(reason, maxTerminationReasonBytes)
}

func (t Termination) Status() Status { return t.Cause().status() }

func (t Termination) Cause() TerminationCause {
	switch {
	case t.failure.Valid():
		return t.failure.Kind().terminationCause()
	case t.output.Valid():
		return TerminationCauseCompletion
	default:
		return t.cause
	}
}

// Reason returns the message of a Failure, or why the process was ended. It is
// empty for a completed process.
func (t Termination) Reason() string {
	if t.failure.Valid() {
		return t.failure.Message()
	}
	return t.reason
}

// CorrelationID returns that of the [Cancellation] that ended the process, if
// any.
func (t Termination) CorrelationID() string { return t.correlationID }

// Output returns the output of a completed process, which can be JSON null.
func (t Termination) Output() (Payload, bool) { return t.output, t.output.Valid() }

func (t Termination) Failure() (Failure, bool) {
	return t.failure, t.failure.Valid()
}

func (t Termination) Valid() bool {
	return t.cause != TerminationCauseInvalid || t.failure.Valid() || t.output.Valid()
}

func (t Termination) wellFormed() bool {
	if t.failure.Valid() || t.output.Valid() {
		return t.failure.Valid() != t.output.Valid() && t.cause == TerminationCauseInvalid && t.reason == "" && t.correlationID == ""
	}
	status := t.cause.status()
	if status != StatusCanceled && status != StatusTimedOut && status != StatusKilled {
		return false
	}
	return ValidTerminationReason(t.reason) && (t.correlationID == "" || status == StatusCanceled && validIdentity(t.correlationID))
}

func (t Termination) requestable() bool {
	status := t.cause.status()
	return t.wellFormed() && (status == StatusCanceled || status == StatusTimedOut)
}

func (t *Termination) MarshalJSONTo(encoder *jsontext.Encoder) error {
	if !t.Valid() {
		return ErrInvalidTermination
	}
	return jsoncodec.Encode(encoder, &terminationWire{
		CorrelationID: t.correlationID,
		Cause:         t.cause,
		Reason:        t.reason,
		Failure:       t.failure,
		Output:        t.output,
	})
}

func (t *Termination) UnmarshalJSONFrom(decoder *jsontext.Decoder) error {
	wire, err := jsoncodec.Decode[terminationWire](decoder)
	if err != nil {
		return fmt.Errorf("%w: decode: %w", ErrInvalidTermination, err)
	}
	value := Termination{
		correlationID: wire.CorrelationID, cause: wire.Cause, reason: wire.Reason, failure: wire.Failure, output: wire.Output,
	}
	if !value.wellFormed() {
		return ErrInvalidTermination
	}
	*t = value
	return nil
}

type terminationWire struct {
	CorrelationID string           `json:"correlation_id,omitempty"`
	Cause         TerminationCause `json:"cause,omitzero"`
	Reason        string           `json:"reason,omitempty"`
	Failure       Failure          `json:"failure,omitzero"`
	Output        Payload          `json:"output,omitzero"`
}

func (Termination) JSONSchemaModel() any { return terminationWire{} }

func (t Termination) equal(other Termination) bool {
	return t.Cause() == other.Cause() && t.reason == other.reason && t.correlationID == other.correlationID && t.failure == other.failure && t.output.Equal(other.output)
}

func (t Termination) descendant() Termination {
	switch t.cause {
	case TerminationCauseInvalid:
		return Termination{cause: TerminationCauseParentCancellation, reason: "parent finished"}
	case TerminationCauseHostCancellation:
		t.cause = TerminationCauseParentCancellation
	case TerminationCauseHostDeadline:
		t.cause = TerminationCauseParentDeadline
	}
	return t
}

func (t Termination) accepts(cause TerminationCause) bool {
	return !t.Valid() || cause.priority() > t.Cause().priority()
}

type terminationPriority uint8

const (
	terminationPriorityOutcome terminationPriority = iota
	terminationPriorityCancellation
	terminationPriorityDeadline
	terminationPriorityKill
)

func (t TerminationCause) priority() terminationPriority {
	switch t {
	case TerminationCauseKill:
		return terminationPriorityKill
	case TerminationCauseHostDeadline, TerminationCauseParentDeadline:
		return terminationPriorityDeadline
	case TerminationCauseHostCancellation, TerminationCauseParentCancellation:
		return terminationPriorityCancellation
	default:
		return terminationPriorityOutcome
	}
}
