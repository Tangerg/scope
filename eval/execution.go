package eval

import (
	"bytes"
	"encoding/json"
	"encoding/json/jsontext"
	jsonv2 "encoding/json/v2"
	"errors"
	"fmt"
	"strings"
	"unicode/utf8"

	"github.com/Tangerg/scope/core/metadata"
	"github.com/Tangerg/scope/jsonschema/jsoncodec"
)

var ErrInvalidExecution = errors.New("eval: invalid execution")

// ExecutionStatus states how a target stopped, not how good its output is. A
// target that failed or ran out of budget can still have an output.
type ExecutionStatus string

const (
	ExecutionCompleted       ExecutionStatus = "completed"
	ExecutionBudgetExhausted ExecutionStatus = "budget_exhausted"
	ExecutionCanceled        ExecutionStatus = "canceled"
	ExecutionFailed          ExecutionStatus = "failed"
)

// Execution is the result of one run of a [Target]. A nil Output means that
// there is none. Copies share what Output refers to, so nothing may change it.
// Every status except [ExecutionCompleted] requires a Reason.
//
// A JSON null decodes into a non-nil Output only if O encodes that as null
// again. The numbers of an untyped O decode as [json.Number].
type Execution[O any] struct {
	Status   ExecutionStatus `json:"status"`
	Output   *O              `json:"output,omitzero"`
	Reason   string          `json:"reason,omitzero"`
	Metadata metadata.Map    `json:"metadata,omitzero"`
}

func (e Execution[O]) Validate() error {
	if !utf8.ValidString(e.Reason) {
		return fmt.Errorf("%w: reason must be valid UTF-8", ErrInvalidExecution)
	}
	switch e.Status {
	case ExecutionCompleted:
		if e.Reason != "" {
			return fmt.Errorf("%w: completed execution cannot have a stop reason", ErrInvalidExecution)
		}
	case ExecutionBudgetExhausted, ExecutionCanceled, ExecutionFailed:
		if strings.TrimSpace(e.Reason) == "" {
			return fmt.Errorf("%w: incomplete execution requires a stop reason", ErrInvalidExecution)
		}
	default:
		return fmt.Errorf("%w: unknown status %q", ErrInvalidExecution, e.Status)
	}
	return nil
}

func (e Execution[O]) snapshot() Execution[O] {
	if e.Output != nil {
		output := *e.Output
		e.Output = &output
	}
	e.Metadata = e.Metadata.Clone()
	return e
}

func (e *Execution[O]) MarshalJSONTo(encoder *jsontext.Encoder) error {
	if err := e.Validate(); err != nil {
		return err
	}
	type wireExecution Execution[O]
	return jsoncodec.Encode(encoder, (*wireExecution)(e))
}

func (e *Execution[O]) UnmarshalJSONFrom(decoder *jsontext.Decoder) error {
	var decoded struct {
		Status   ExecutionStatus `json:"status"`
		Output   json.RawMessage `json:"output,omitzero"`
		Reason   string          `json:"reason,omitzero"`
		Metadata metadata.Map    `json:"metadata,omitzero"`
	}
	if err := jsoncodec.Admit(decoder, &decoded, ErrInvalidExecution, "execution", nil); err != nil {
		return err
	}
	candidate := Execution[O]{Status: decoded.Status, Reason: decoded.Reason, Metadata: decoded.Metadata}
	if decoded.Output != nil {
		output, decodeErr := jsoncodec.Unmarshal[O](decoded.Output)
		if decodeErr != nil {
			return fmt.Errorf("%w: decode output: %w", ErrInvalidExecution, decodeErr)
		}
		candidate.Output = &output
		if bytes.Equal(bytes.TrimSpace(decoded.Output), []byte("null")) {
			encoded, err := jsonv2.Marshal(candidate.Output)
			if err != nil {
				return fmt.Errorf("%w: encode null output: %w", ErrInvalidExecution, err)
			}
			if !bytes.Equal(bytes.TrimSpace(encoded), []byte("null")) {
				return fmt.Errorf("%w: output codec cannot preserve null", ErrInvalidExecution)
			}
		}
	}
	if err := candidate.Validate(); err != nil {
		return err
	}
	*e = candidate
	return nil
}
