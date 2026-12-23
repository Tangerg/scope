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

// Request is the input of one exchange. System messages come before all others.
// Validate does not require tool calls to be answered, because providers differ
// in the histories they accept; [ValidateTranscript] does.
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

// NewRequest returns a validated request that shares nothing with messages.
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

// Resolve validates r and lays its options over defaults. The result shares r's
// input and owns its options.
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

// ReducibleToolResults yields the results in r whose Output a context reduction
// may change in place. It skips those a provider must receive unchanged and
// fails with ErrContextReplay at an incomplete exchange.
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
				if record.native == nil && record.portable.Kind == PartToolResult && !yield(record.portable.ToolResult, nil) {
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
