package chat

import (
	"encoding/json/jsontext"
	"errors"
	"fmt"
	"iter"
	"slices"

	toolcontract "github.com/Tangerg/scope/core/tool"
	"github.com/Tangerg/scope/jsonschema/jsoncodec"
)

var ErrInvalidRequest = errors.New("chat: invalid request")

// Request is the complete provider-neutral input to a chat model. NewRequest
// and Clone snapshot every mutable nested value before middleware or providers
// receive it.
type Request struct {
	Messages   []Message                 `json:"messages" jsonschema:"minItems=1"`
	Tools      []toolcontract.Definition `json:"tools,omitempty"`
	Discovery  *ToolDiscovery            `json:"tool_discovery,omitzero"`
	ToolChoice *ToolChoice               `json:"tool_choice,omitzero"`
	Options    Options                   `json:"options,omitzero"`
}

func (r *Request) Clone() *Request {
	if r == nil {
		return nil
	}
	clone := &Request{
		Messages:   make([]Message, len(r.Messages)),
		Tools:      slices.Clone(r.Tools),
		Discovery:  r.Discovery.Clone(),
		ToolChoice: r.ToolChoice.Clone(),
		Options:    r.Options.Clone(),
	}
	copy(clone.Messages, r.Messages)
	for i := range clone.Messages {
		clone.Messages[i].detach()
	}
	return clone
}

// NewRequest snapshots all nested values, then validates message structure and
// the leading system prefix. Cross-message call/result pairing is outside
// this structural contract; providers own their conversation sequencing rules.
func NewRequest(messages ...Message) (*Request, error) {
	r := (&Request{Messages: messages}).Clone()
	if err := r.Validate(); err != nil {
		return nil, err
	}
	return r, nil
}

func (r *Request) Validate() error {
	if r == nil {
		return fmt.Errorf("%w: nil request", ErrInvalidRequest)
	}
	for i := range r.Messages {
		if err := r.Messages[i].Validate(); err != nil {
			return fmt.Errorf("%w: messages[%d]: %w", ErrInvalidRequest, i, err)
		}
	}
	if err := r.Discovery.validateDefinitions(r.Tools); err != nil {
		return err
	}
	if err := r.Options.Validate(); err != nil {
		return fmt.Errorf("%w: %w", ErrInvalidRequest, err)
	}
	return r.validateEnvelope()
}

// Resolve admits r and returns the request a model serves: r with its options
// laid over defaults. A provider maps the result without validating it again.
// The result shares r's input and owns its options; r is unchanged.
func (r *Request) Resolve(defaults Options) (*Request, error) {
	if err := r.Validate(); err != nil {
		return nil, err
	}
	options, err := defaults.resolve(r.Options)
	if err != nil {
		return nil, err
	}
	resolved := *r
	resolved.Options = options
	return &resolved, nil
}

func (r *Request) validateEnvelope() error {
	if len(r.Messages) == 0 {
		return fmt.Errorf("%w: at least one message is required", ErrInvalidRequest)
	}
	for i := 1; i < len(r.Messages); i++ {
		if r.Messages[i].Role == RoleSystem && r.Messages[i-1].Role != RoleSystem {
			return fmt.Errorf("%w: system messages must form a leading prefix", ErrInvalidRequest)
		}
	}
	return validateToolCatalog(r.Tools, r.Discovery, r.ToolChoice)
}

// ReducibleToolResults visits the ordinary tool results whose output may
// change during context reduction. It borrows the request. Callers can edit
// each Output in place on their own snapshot, keeping the outcome intact.
// An incomplete or ambiguous exchange stops iteration with ErrContextReplay.
func (r *Request) ReducibleToolResults() iter.Seq2[*ToolResult, error] {
	return func(yield func(*ToolResult, error) bool) {
		cursor := replayCursor{messages: r.Messages, nativeDiscovery: r.Discovery != nil}
		for len(cursor.messages) > 0 {
			records, err := cursor.next()
			if err != nil {
				yield(nil, err)
				return
			}
			for _, record := range records {
				if record.evidence == nil && record.portable.Kind == PartToolResult && !yield(record.portable.ToolResult, nil) {
					return
				}
			}
		}
	}
}

func (r *Request) MarshalJSONTo(encoder *jsontext.Encoder) error {
	if err := r.validateEnvelope(); err != nil {
		return err
	}
	return encode(encoder, (*wireRequest)(r), ErrInvalidRequest)
}

func (r *Request) UnmarshalJSONFrom(decoder *jsontext.Decoder) error {
	return jsoncodec.Admit(decoder, (*wireRequest)(r), ErrInvalidRequest, "chat request", func(value *wireRequest) error {
		return (*Request)(value).validateEnvelope()
	})
}

type wireRequest Request

func (Request) JSONSchemaModel() any { return wireRequest{} }
