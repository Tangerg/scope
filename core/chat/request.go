package chat

import (
	"encoding/json/jsontext"
	"errors"
	"fmt"
	"iter"
	"slices"

	"github.com/Tangerg/scope/core/internal/wirejson"
	toolcontract "github.com/Tangerg/scope/core/tool"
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
	for index := range r.Messages {
		clone.Messages[index] = r.Messages[index].Clone()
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
	if len(r.Messages) == 0 {
		return fmt.Errorf("%w: at least one message is required", ErrInvalidRequest)
	}
	for i := range r.Messages {
		if err := r.Messages[i].Validate(); err != nil {
			return fmt.Errorf("%w: messages[%d]: %w", ErrInvalidRequest, i, err)
		}
		if r.Messages[i].Role == RoleSystem && i > 0 && r.Messages[i-1].Role != RoleSystem {
			return fmt.Errorf("%w: system messages must form a leading prefix", ErrInvalidRequest)
		}
	}
	toolNames, err := r.validateTools()
	if err != nil {
		return err
	}
	if err := r.validateToolChoice(toolNames); err != nil {
		return err
	}
	if err := r.Discovery.validate(toolNames); err != nil {
		return err
	}
	if err := r.Options.Validate(); err != nil {
		return fmt.Errorf("%w: %w", ErrInvalidRequest, err)
	}
	return nil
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

func (r *Request) validateTools() (map[string]struct{}, error) {
	toolNames := make(map[string]struct{}, len(r.Tools))
	for i := range r.Tools {
		if err := r.Tools[i].Validate(); err != nil {
			return nil, fmt.Errorf("%w: tools[%d]: %w", ErrInvalidRequest, i, err)
		}
		if err := ValidateToolName(r.Tools[i].Name); err != nil {
			return nil, err
		}
		if _, duplicate := toolNames[r.Tools[i].Name]; duplicate {
			return nil, fmt.Errorf("%w: duplicate tool name %q", ErrInvalidRequest, r.Tools[i].Name)
		}
		toolNames[r.Tools[i].Name] = struct{}{}
	}
	return toolNames, nil
}

func (r *Request) validateToolChoice(toolNames map[string]struct{}) error {
	if r.ToolChoice == nil {
		return nil
	}
	if len(r.Tools) == 0 {
		return fmt.Errorf("%w: tool_choice requires at least one tool", ErrInvalidRequest)
	}
	if err := r.ToolChoice.Validate(); err != nil {
		return fmt.Errorf("%w: tool_choice: %w", ErrInvalidRequest, err)
	}
	if _, exists := toolNames[r.ToolChoice.Name]; r.ToolChoice.Mode == ToolChoiceNamed && !exists {
		return fmt.Errorf("%w: tool_choice names undefined tool %q", ErrInvalidRequest, r.ToolChoice.Name)
	}
	return nil
}

func (r *Request) MarshalJSONTo(encoder *jsontext.Encoder) error {
	if err := r.Validate(); err != nil {
		return err
	}
	return wirejson.Encode(encoder, (*wireRequest)(r))
}

func (r *Request) UnmarshalJSONFrom(decoder *jsontext.Decoder) error {
	return wirejson.Admit(decoder, (*wireRequest)(r), ErrInvalidRequest, "chat request", func(value *wireRequest) error {
		return (*Request)(value).Validate()
	})
}

type wireRequest Request

func (Request) JSONSchemaModel() any { return wireRequest{} }
