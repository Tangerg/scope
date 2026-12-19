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

// ExecutionStatus describes how a target stopped, independently of the quality
// of its output. A failed or exhausted execution may still produce a candidate
// that can be graded. Completed never implies a passing assessment.
type ExecutionStatus string

const (
	ExecutionCompleted       ExecutionStatus = "completed"
	ExecutionBudgetExhausted ExecutionStatus = "budget_exhausted"
	ExecutionCanceled        ExecutionStatus = "canceled"
	ExecutionFailed          ExecutionStatus = "failed"
)

// Execution is the target's receipt for one invocation. A nil Output means no
// candidate; a present empty candidate is not nil. A present JSON null is valid
// only when O's codec preserves null. Objects the output references stay borrowed
// read-only, like Case.Subject. Dynamic JSON numbers decode as [json.Number].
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

func (e *Execution[O]) UnmarshalJSON(data []byte) error {
	var decoded struct {
		Status   ExecutionStatus `json:"status"`
		Output   json.RawMessage `json:"output,omitzero"`
		Reason   string          `json:"reason,omitzero"`
		Metadata metadata.Map    `json:"metadata,omitzero"`
	}
	if err := jsonv2.Unmarshal(data, &decoded, jsonv2.RejectUnknownMembers(true)); err != nil {
		return fmt.Errorf("%w: decode: %w", ErrInvalidExecution, err)
	}
	candidate := Execution[O]{Status: decoded.Status, Reason: decoded.Reason, Metadata: decoded.Metadata}
	// Decode into O without losing the outer presence bit. The codec must also
	// preserve null; Go's default scalar decoder otherwise invents a zero value.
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
