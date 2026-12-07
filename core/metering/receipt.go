// Package metering carries evidence for auxiliary calls across one execution
// boundary. It borrows chat.Usage for counts and distinguishes missing values.
package metering

import (
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"strings"
	"unicode/utf8"

	"github.com/Tangerg/scope/core/chat"
	coredecision "github.com/Tangerg/scope/core/decision"
	"github.com/Tangerg/scope/core/invocation"
)

type Source string

const (
	Generation Source = "generation"
	Summary    Source = "summary"
	Decision   Source = "decision"
	Retrieval  Source = "retrieval"
	ToolSearch Source = "tool_search"
	Embedding  Source = "embedding"
)

// Receipt identifies one underlying call. Reusing the same provider-assigned
// identity lets multiple projections refer to a single chargeable invocation.
type Receipt struct {
	ID            string      `json:"id"`
	Source        Source      `json:"source"`
	Model         string      `json:"model,omitzero"`
	Tokens        *chat.Usage `json:"tokens,omitzero"`
	InputUnknown  bool        `json:"input_unknown,omitzero"`
	OutputUnknown bool        `json:"output_unknown,omitzero"`
}

func (r Receipt) Validate() error {
	if strings.TrimSpace(r.ID) != r.ID || r.ID == "" || !utf8.ValidString(r.ID) || len(r.ID) > 512 || !utf8.ValidString(r.Model) {
		return errors.New("metering: invalid receipt identity")
	}
	switch r.Source {
	case Generation, Summary, Decision, Retrieval, ToolSearch, Embedding:
	default:
		return fmt.Errorf("metering: invalid source %q", r.Source)
	}
	if r.Tokens == nil {
		if r.InputUnknown || r.OutputUnknown {
			return errors.New("metering: absent usage already conveys missing counts")
		}
		return nil
	}
	if r.InputUnknown && r.Tokens.InputTokens != 0 || r.OutputUnknown && r.Tokens.OutputTokens != 0 {
		return errors.New("metering: an unknown dimension cannot carry a count")
	}
	return r.Tokens.Validate()
}

func (r Receipt) Clone() Receipt {
	if r.Tokens != nil {
		r.Tokens = new(r.Tokens.Clone())
	}
	return r
}

// Chat derives a receipt from a completed or partially observed model call.
// Use a namespace identifying the provider binding when it supplies IDs.
func Chat(source Source, binding string, response *chat.Response) Receipt {
	r := Receipt{Source: source}
	if response != nil && response.Metadata != nil {
		r.ID = response.Metadata.ID
		r.Model = response.Metadata.Model
		r.Tokens = response.Metadata.Usage
	}
	r.ID = identity(binding, r.ID)
	return r.Clone()
}

func DecisionCall(binding string, response *coredecision.Response) Receipt {
	r := Receipt{Source: Decision}
	var id string
	if response != nil && response.Metadata != nil {
		metadata := response.Metadata
		r.Model = metadata.Model
		id = metadata.ID
		if metadata.Usage != nil {
			r.Tokens = &chat.Usage{}
			r.InputUnknown = metadata.Usage.InputTokens == nil
			r.OutputUnknown = metadata.Usage.OutputTokens == nil
			if !r.InputUnknown {
				r.Tokens.InputTokens = *metadata.Usage.InputTokens
			}
			if !r.OutputUnknown {
				r.Tokens.OutputTokens = *metadata.Usage.OutputTokens
			}
		}
	}
	r.ID = identity(binding, id)
	return r
}

func identity(binding, providerID string) string {
	if providerID == "" || binding == "" {
		return rand.Text()
	}
	return fmt.Sprintf("%d:%s%s", len(binding), binding, providerID)
}

type recordKey struct{}

// WithRecorder passes an optional evidence sink to nested calls. It carries no
// execution authority. A result or settlement still owns the durable evidence.
func WithRecorder(ctx context.Context, record func(Receipt) error) context.Context {
	return context.WithValue(ctx, recordKey{}, record)
}

func Record(ctx context.Context, receipt Receipt) error {
	record, ok := ctx.Value(recordKey{}).(func(Receipt) error)
	if !ok || record == nil {
		return nil
	}
	if err := receipt.Validate(); err != nil {
		return err
	}
	return record(receipt.Clone())
}

// RecordCall records a dispatched or possibly dispatched model call. A recorder
// failure cannot change the provider's execution evidence or erase its error.
func RecordCall(ctx context.Context, receipt Receipt, callErr error) error {
	kind := invocation.ClassifyFailure(callErr)
	if kind == invocation.FailureNotExecuted {
		return callErr
	}
	if err := Record(ctx, receipt); err != nil {
		if callErr == nil {
			kind = invocation.FailureFailed
		}
		return &invocation.Failure{Kind: kind, Cause: errors.Join(callErr, err)}
	}
	return callErr
}
