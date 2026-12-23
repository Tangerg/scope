package run

import (
	"encoding/json/jsontext"
	"errors"
	"fmt"
	"slices"

	"github.com/Tangerg/scope/agent/internal/enum"
	"github.com/Tangerg/scope/jsonschema/jsoncodec"
)

var ErrInvalidFailure = errors.New("run: invalid failure")

// FailureKind is the source of a failure. It does not say whether to retry.
type FailureKind string

const (
	FailureKindInvalid FailureKind = ""
	// FailureKindExecution is an error of the Program or an exhausted limit.
	FailureKindExecution FailureKind = "execution"
	// FailureKindContract is an invalid value or a missing capability.
	FailureKindContract FailureKind = "contract"
	// FailureKindExternal is an error from outside the Program.
	FailureKindExternal FailureKind = "external"
	// FailureKindPanic is a panic in a callback.
	FailureKindPanic FailureKind = "panic"
)

func (FailureKind) JSONSchemaEnum() []string {
	return []string{string(FailureKindExecution), string(FailureKindContract), string(FailureKindExternal), string(FailureKindPanic)}
}

func (f FailureKind) Valid() bool { return slices.Contains(f.JSONSchemaEnum(), string(f)) }

func (f FailureKind) String() string { return enum.String(f) }

func (f FailureKind) terminationCause() TerminationCause {
	switch f {
	case FailureKindContract:
		return TerminationCauseContractFailure
	case FailureKindExternal:
		return TerminationCauseExternalFailure
	case FailureKindPanic:
		return TerminationCausePanic
	default:
		return TerminationCauseExecutionFailure
	}
}

// FailureClassification is a Failure without its message, which can contain
// sensitive text.
type FailureClassification struct {
	kind FailureKind
	code string
}

func (f FailureClassification) Kind() FailureKind { return f.kind }

func (f FailureClassification) Code() string { return f.code }

func (f FailureClassification) Valid() bool {
	return f.kind != FailureKindInvalid
}

// Failure returns a Failure with this classification and the message
// NormalizeDiagnostic makes of diagnostic.
func (f FailureClassification) Failure(diagnostic string) Failure {
	return Failure{classification: f, message: NormalizeDiagnostic(diagnostic)}
}

func (f FailureClassification) causedBy(err error) Failure {
	if sealed, ok := errors.AsType[*callbackError](err); ok && sealed != nil && sealed.panicked {
		f.kind = FailureKindPanic
	}
	return f.Failure(err.Error())
}

// NewFailureClassification panics if kind or code is invalid.
func NewFailureClassification(kind FailureKind, code string) FailureClassification {
	classification, err := admitClassification(kind, code)
	if err != nil {
		panic(err)
	}
	return classification
}

func admitClassification(kind FailureKind, code string) (FailureClassification, error) {
	if !kind.Valid() || !QualifiedName(code).Valid() {
		return FailureClassification{}, fmt.Errorf("%w: kind is required and code must be a lowercase qualified name containing at most %d bytes", ErrInvalidFailure, maxQualifiedNameBytes)
	}
	return FailureClassification{kind: kind, code: code}, nil
}

// Failure is why a process or an Effect failed. Compare its Classification, not
// its message. The message is recorded and must not contain secrets.
type Failure struct {
	classification FailureClassification
	message        string
}

func (f Failure) Kind() FailureKind { return f.classification.kind }

func (f Failure) Code() string { return f.classification.code }

func (f Failure) Message() string { return f.message }

func (f Failure) String() string { return f.classification.code + ": " + f.message }

func (f Failure) Classification() FailureClassification { return f.classification }

func (f Failure) Valid() bool { return f.classification.Valid() }

// Err returns f as an error that keeps its classification: a callback that
// returns or wraps it fails its process with the code of f. It returns nil for
// the zero Failure.
func (f Failure) Err() error {
	if !f.Valid() {
		return nil
	}
	return &ClassifiedError{failure: f}
}

func (f *Failure) MarshalJSONTo(encoder *jsontext.Encoder) error {
	if !f.Valid() {
		return ErrInvalidFailure
	}
	return jsoncodec.Encode(encoder, &failureWire{Kind: f.classification.kind, Code: f.classification.code, Message: f.message})
}

func (f *Failure) UnmarshalJSONFrom(decoder *jsontext.Decoder) error {
	wire, err := jsoncodec.Decode[failureWire](decoder)
	if err != nil {
		return fmt.Errorf("%w: decode: %w", ErrInvalidFailure, err)
	}
	classification, err := admitClassification(wire.Kind, wire.Code)
	if err != nil {
		return err
	}
	if !ValidDiagnostic(wire.Message) {
		return fmt.Errorf("%w: message must be non-empty, trimmed UTF-8 within %d bytes", ErrInvalidFailure, MaxDiagnosticBytes)
	}
	*f = Failure{classification: classification, message: wire.Message}
	return nil
}

type failureWire struct {
	Kind    FailureKind `json:"kind"`
	Code    string      `json:"code"`
	Message string      `json:"message"`
}

func (Failure) JSONSchemaModel() any { return failureWire{} }

func (f Failure) termination() Termination {
	return Termination{failure: f}
}

var (
	failureChildAdmissionRejected = NewFailureClassification(FailureKindExternal, "runtime.child.admission.rejected")
	failureChildRequestCanceled   = NewFailureClassification(FailureKindExecution, "runtime.child.request.canceled")
	failureChildRequestInvalid    = NewFailureClassification(FailureKindContract, "runtime.child.request.invalid")
	failureDispatchCanceled       = NewFailureClassification(FailureKindExecution, "runtime.dispatch.canceled")
	failureDispatchFailed         = NewFailureClassification(FailureKindExternal, "runtime.dispatch.failed")
	failureProcessSnapshotFailed  = NewFailureClassification(FailureKindExecution, "runtime.process.snapshot.failed")
	failureProcessStartFailed     = NewFailureClassification(FailureKindExecution, "runtime.process.start.failed")
	failureExecutionStepFailed    = NewFailureClassification(FailureKindExecution, "execution.step.failed")
)
